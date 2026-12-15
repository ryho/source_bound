package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

type checkoutConfig struct {
	key, webhookSecret, origin string
	taxCode                    string
	amount                     int64
	marginCents, reserveBPS    int64
	client                     *http.Client
	lulu                       *luluConfig
}

func loadCheckout() (*checkoutConfig, error) {
	return loadCheckoutSettings(os.Getenv)
}

func loadCheckoutSettings(setting func(string) string) (*checkoutConfig, error) {
	key := setting("STRIPE_SECRET_KEY")
	if key == "" {
		return nil, nil
	}
	if !strings.HasPrefix(key, "sk_test_") && !strings.HasPrefix(key, "rk_test_") {
		return nil, errors.New("print checkout requires a Stripe test key")
	}
	secret := setting("STRIPE_WEBHOOK_SECRET")
	origin, err := url.Parse(setting("SOURCEBOUND_PUBLIC_URL"))
	if err != nil || origin.Hostname() == "" || origin.User != nil || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" ||
		(origin.Path != "" && origin.Path != "/") ||
		(origin.Scheme != "https" && !(origin.Scheme == "http" && (origin.Hostname() == "localhost" || origin.Hostname() == "127.0.0.1"))) {
		return nil, errors.New("SOURCEBOUND_PUBLIC_URL must be an HTTPS origin or a local HTTP origin")
	}
	amount, err := strconv.ParseInt(setting("SOURCEBOUND_PRINT_PRICE_CENTS"), 10, 64)
	if err != nil || amount < 50 || amount > 99999999 || !strings.HasPrefix(secret, "whsec_") {
		return nil, errors.New("print checkout requires SOURCEBOUND_PRINT_PRICE_CENTS (50–99999999) and STRIPE_WEBHOOK_SECRET")
	}
	taxCode := setting("SOURCEBOUND_PRINT_TAX_CODE")
	if taxCode != "" {
		code, valid := strings.CutPrefix(taxCode, "txcd_")
		if len(code) != 8 || !valid || strings.Trim(code, "0123456789") != "" {
			return nil, errors.New("SOURCEBOUND_PRINT_TAX_CODE must be a Stripe product tax code")
		}
	}
	c := &checkoutConfig{
		key: key, webhookSecret: secret, amount: amount, taxCode: taxCode,
		origin: origin.Scheme + "://" + origin.Host,
		client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}
	c.marginCents, c.reserveBPS = 500, 290
	for key, target := range map[string]*int64{"SOURCEBOUND_PRINT_MARGIN_CENTS": &c.marginCents, "SOURCEBOUND_PAYMENT_RESERVE_BPS": &c.reserveBPS} {
		if value := setting(key); value != "" {
			parsed, e := strconv.ParseInt(value, 10, 64)
			if e != nil || parsed < 0 || (key == "SOURCEBOUND_PRINT_MARGIN_CENTS" && parsed > 100000) || (key == "SOURCEBOUND_PAYMENT_RESERVE_BPS" && parsed > 2500) {
				return nil, errors.New("Invalid print pricing configuration: " + key)
			}
			*target = parsed
		}
	}
	c.lulu, err = loadLuluSettings(c.client, setting)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (c *checkoutConfig) displayPrice() string {
	return fmt.Sprintf("$%d.%02d", c.amount/100, c.amount%100)
}

func (jobs *repositoryJobs) startCheckoutHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c := jobs.checkout
	if origin := r.Header.Get("Origin"); (origin != "" && origin != c.origin) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		writeAPIError(w, http.StatusForbidden, "Start checkout from the repository page.")
		return
	}
	ctx := r.Context()
	job, err := jobs.find(ctx, r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return
	}
	if job.status != "ready" {
		writeAPIError(w, http.StatusConflict, "The PDF needs to be ready before checkout.")
		return
	}
	if !job.canDistribute(jobs.enforceLicense) {
		writeAPIError(w, http.StatusForbidden, "This snapshot needs a license review before checkout.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMetadataBytes)
	if err := r.ParseForm(); err != nil {
		writeAPIError(w, http.StatusBadRequest, "Invalid checkout form.")
		return
	}
	if quoteID := r.PostForm.Get("quote_id"); quoteID != "" {
		jobs.checkoutSavedQuote(w, r, job, quoteID)
		return
	}
	if job.atCost && (c.lulu == nil || !c.lulu.generatedFiles()) {
		writeAPIError(w, http.StatusConflict, "At-cost checkout requires a current Lulu quote.")
		return
	}
	volumes, err := checkoutVolumes(r.PostForm, max(len(job.volumePages), job.printFileCount))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	amount := c.amount * int64(max(1, len(volumes)))
	if amount > 99999999 {
		writeAPIError(w, http.StatusBadRequest, "The selected volumes exceed the checkout amount limit.")
		return
	}
	var fulfillment string
	var quote printQuote
	var packageID string
	if c.lulu != nil {
		if !c.lulu.supports(job) {
			writeAPIError(w, http.StatusConflict, "Lulu print files are unavailable for this snapshot.")
			return
		}
		fulfillment = "awaiting_payment"
		if c.lulu.generatedFiles() {
			packageID = c.lulu.packageID
			address, err := quoteAddress(r)
			if err != nil {
				writeAPIError(w, http.StatusBadRequest, err.Error())
				return
			}
			option, optionErr := selectedPrintOption(r.PostForm.Get("print_option"))
			copies, copyErr := checkoutCopies(r.PostForm)
			if optionErr != nil || copyErr != nil {
				writeAPIError(w, http.StatusBadRequest, "Choose valid printing options and copy quantity.")
				return
			}
			quote, err = jobs.purchaseQuote(ctx, job, volumes, address, option, copies, r.PostForm.Get("shipping_level"))
			if err != nil {
				log.Printf("quote Lulu shipping for snapshot %s: %v", job.id, err)
				writeAPIError(w, http.StatusBadGateway, "Could not quote standard shipping. Check the address and try again.")
				return
			}
			amount = quote.booksAmount()
			packageID = option.Package
			if quote.shipping > 99999999-amount {
				writeAPIError(w, http.StatusBadRequest, "The order exceeds the checkout amount limit.")
				return
			}
		}
	}
	orderID := rand.Text()
	record := storedRecord{ID: orderID, Kind: "order", OrderViewToken: rand.Text(), Snapshot: job.id, Repository: job.repository, Created: time.Now().Unix(), Amount: amount, LuluStatus: fulfillment, Volumes: volumes, Package: packageID, Shipping: quote.shipping, ShippingLevel: quote.shippingLevel, Cost: quote.vendorCost, Destination: quote.destination, Copies: quote.copies, UnitAmounts: quote.unitAmounts, PrintOption: quote.optionLabel}
	if err := jobs.store.putOrder(ctx, &record); err != nil {
		writeJobError(w, err)
		return
	}
	session, err := c.createSession(ctx, job, orderID, record.OrderViewToken, volumes, quote)
	if err != nil {
		log.Printf("create Stripe Checkout Session for order %s: %v", orderID, err)
		writeAPIError(w, http.StatusBadGateway, "Could not open Stripe Checkout. Return to the repository page and try again.")
		return
	}
	if err := jobs.store.update(ctx, "order", orderID, func(r *storedRecord) error {
		if r.Session != "" && r.Session != session.ID {
			return errConflict
		}
		r.Session = session.ID
		return nil
	}); err != nil {
		writeJobError(w, err)
		return
	}
	http.Redirect(w, r, session.URL, http.StatusSeeOther)
}

func checkoutVolumes(form url.Values, count int) ([]int, error) {
	if count == 0 {
		return []int{}, nil
	}
	switch form.Get("selection") {
	case "first":
		return []int{1}, nil
	case "all":
		volumes := make([]int, count)
		for i := range volumes {
			volumes[i] = i + 1
		}
		return volumes, nil
	case "selected":
		values := form["volume"]
		if len(values) == 0 || len(values) > count {
			break
		}
		volumes := make([]int, 0, len(values))
		for _, value := range values {
			number, err := strconv.Atoi(value)
			if err != nil || number < 1 || number > count || slices.Contains(volumes, number) {
				return nil, errors.New("Invalid volume selection.")
			}
			volumes = append(volumes, number)
		}
		slices.Sort(volumes)
		return volumes, nil
	}
	return nil, errors.New("Choose at least one volume.")
}

type stripeCheckoutSession struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

func (c *checkoutConfig) createSession(ctx context.Context, job repositoryJob, orderID, viewToken string, volumes []int, quote printQuote) (stripeCheckoutSession, error) {
	page := c.origin + "/checkout.html?id=" + job.id
	values := url.Values{
		"mode":                {"payment"},
		"client_reference_id": {orderID},
		"success_url":         {c.origin + "/order.html?id=" + url.QueryEscape(orderID) + "#token=" + url.QueryEscape(viewToken)},
		"cancel_url":          {page},
		"shipping_address_collection[allowed_countries][0]": {"US"},
		"adaptive_pricing[enabled]":                         {"false"},
	}
	if c.lulu != nil {
		values.Set("phone_number_collection[enabled]", "true")
	}
	if c.taxCode != "" {
		values.Set("automatic_tax[enabled]", "true")
	}
	if quote.sessionExpires > 0 {
		values.Set("expires_at", strconv.FormatInt(quote.sessionExpires, 10))
	}
	if quote.destination != "" {
		const rate = "shipping_options[0][shipping_rate_data]"
		shippingLabel := "Standard shipping"
		if quote.shippingName != "" {
			shippingLabel = quote.shippingName
		}
		values.Set(rate+"[display_name]", shippingLabel)
		values.Set(rate+"[type]", "fixed_amount")
		values.Set(rate+"[fixed_amount][currency]", "usd")
		values.Set(rate+"[fixed_amount][amount]", strconv.FormatInt(quote.shipping, 10))
		if c.taxCode != "" {
			values.Set(rate+"[tax_behavior]", "exclusive")
			values.Set(rate+"[tax_code]", "txcd_92010001")
		}
		values.Set("custom_text[shipping_address][message]", "Use the same shipping address you entered for the quote.")
	}
	for i := range max(1, len(volumes)) {
		line := fmt.Sprintf("line_items[%d]", i)
		title := "Printed copy of " + job.repository
		if len(volumes) > 0 {
			title += fmt.Sprintf(" · Volume %d", volumes[i])
		}
		if quote.optionLabel != "" {
			title += " · " + quote.optionLabel
		}
		values.Set(line+"[quantity]", strconv.Itoa(max(1, quote.copies)))
		values.Set(line+"[price_data][currency]", "usd")
		unit := c.amount
		if len(quote.unitAmounts) > i {
			unit = quote.unitAmounts[i]
		}
		values.Set(line+"[price_data][unit_amount]", strconv.FormatInt(unit, 10))
		values.Set(line+"[price_data][product_data][name]", title)
		if c.taxCode != "" {
			values.Set(line+"[price_data][tax_behavior]", "exclusive")
			values.Set(line+"[price_data][product_data][tax_code]", c.taxCode)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.stripe.com/v1/checkout/sessions", strings.NewReader(values.Encode()))
	if err != nil {
		return stripeCheckoutSession{}, err
	}
	req.SetBasicAuth(c.key, "")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Idempotency-Key", orderID)
	resp, err := c.client.Do(req)
	if err != nil {
		return stripeCheckoutSession{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error struct {
				Type  string `json:"type"`
				Code  string `json:"code"`
				Param string `json:"param"`
			} `json:"error"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&failure); err != nil {
			return stripeCheckoutSession{}, fmt.Errorf("Stripe returned HTTP %d (request %q)", resp.StatusCode, resp.Header.Get("Request-Id"))
		}
		return stripeCheckoutSession{}, fmt.Errorf("Stripe returned HTTP %d (request %q, type %q, code %q, parameter %q)",
			resp.StatusCode, resp.Header.Get("Request-Id"), failure.Error.Type, failure.Error.Code, failure.Error.Param)
	}
	var session stripeCheckoutSession
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&session); err != nil {
		return stripeCheckoutSession{}, err
	}
	target, err := url.Parse(session.URL)
	if err != nil || !strings.HasPrefix(session.ID, "cs_test_") || target.Scheme != "https" || target.Host != "checkout.stripe.com" || target.User != nil {
		return stripeCheckoutSession{}, errors.New("Stripe returned an invalid checkout URL")
	}
	return session, nil
}

func (jobs *repositoryJobs) stripeWebhookHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	// API Gateway's HTTP adapter splits comma-separated headers into values.
	// Reassemble Stripe's timestamp and signature(s) before verifying them.
	signature := strings.Join(r.Header.Values("Stripe-Signature"), ",")
	if err != nil || !validStripeSignature(body, signature, jobs.checkout.webhookSecret, time.Now()) {
		stamp := int64(0)
		for _, part := range strings.Split(signature, ",") {
			key, value, _ := strings.Cut(strings.TrimSpace(part), "=")
			if key == "t" {
				stamp, _ = strconv.ParseInt(value, 10, 64)
			}
		}
		log.Printf("Rejected Stripe webhook: read_error=%t signature_present=%t payload_bytes=%d timestamp_skew_seconds=%d", err != nil, signature != "", len(body), time.Now().Unix()-stamp)
		writeAPIError(w, http.StatusBadRequest, "Invalid Stripe webhook signature or body.")
		return
	}
	var event struct {
		Type string `json:"type"`
		Live bool   `json:"livemode"`
		Data struct {
			Object struct {
				ID            string          `json:"id"`
				OrderID       string          `json:"client_reference_id"`
				PaymentStatus string          `json:"payment_status"`
				Currency      string          `json:"currency"`
				Subtotal      int64           `json:"amount_subtotal"`
				Total         int64           `json:"amount_total"`
				Shipping      *stripeShipping `json:"shipping_details"`
				Collected     *struct {
					Shipping *stripeShipping `json:"shipping_details"`
				} `json:"collected_information"`
				Customer struct {
					Email string `json:"email"`
					Phone string `json:"phone"`
				} `json:"customer_details"`
				Details *struct {
					Tax      int64 `json:"amount_tax"`
					Shipping int64 `json:"amount_shipping"`
					Discount int64 `json:"amount_discount"`
				} `json:"total_details"`
			} `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &event); err != nil {
		writeAPIError(w, http.StatusBadRequest, "Invalid Stripe webhook event.")
		return
	}
	session := event.Data.Object
	if !event.Live && (event.Type == "checkout.session.completed" || event.Type == "checkout.session.async_payment_succeeded") &&
		session.PaymentStatus == "paid" && session.Currency == "usd" && strings.HasPrefix(session.ID, "cs_test_") && session.OrderID != "" {
		details := session.Details
		if details == nil || details.Shipping < 0 || details.Discount != 0 || details.Tax < 0 ||
			session.Subtotal <= 0 || session.Total < session.Subtotal || session.Total-session.Subtotal < details.Shipping ||
			session.Total-session.Subtotal-details.Shipping != details.Tax {
			writeAPIError(w, http.StatusBadRequest, "Unexpected Stripe Checkout totals.")
			return
		}
		shipping := session.Shipping
		if session.Collected != nil && session.Collected.Shipping != nil {
			shipping = session.Collected.Shipping
		}
		address := luluAddress{Email: session.Customer.Email, Phone: session.Customer.Phone}
		if shipping != nil {
			address.Name = shipping.Name
			address.Street1, address.Street2 = shipping.Address.Line1, shipping.Address.Line2
			address.City, address.State = shipping.Address.City, shipping.Address.State
			address.Country, address.Postcode = shipping.Address.Country, shipping.Address.PostalCode
		}
		if err := jobs.recordPayment(r.Context(), session.OrderID, session.ID, session.Subtotal,
			details.Shipping, details.Tax, session.Total, address); err != nil {
			writeJobError(w, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func validStripeSignature(body []byte, header, secret string, now time.Time) bool {
	var timestamp string
	var signatures []string
	for _, part := range strings.Split(header, ",") {
		key, value, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch key {
		case "t":
			timestamp = value
		case "v1":
			signatures = append(signatures, value)
		}
	}
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || seconds < now.Unix()-300 || seconds > now.Unix()+300 {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	expected := mac.Sum(nil)
	for _, signature := range signatures {
		actual, err := hex.DecodeString(signature)
		if err == nil && hmac.Equal(actual, expected) {
			return true
		}
	}
	return false
}
