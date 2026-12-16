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

var errStripeInFlight = errors.New("Stripe is still processing the idempotent request")

type checkoutConfig struct {
	live                       bool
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
	mode, err := paymentMode(setting)
	if err != nil {
		return nil, err
	}
	keyMode := "test"
	if mode == "live" {
		keyMode = "live"
	}
	if !strings.HasPrefix(key, "sk_"+keyMode+"_") && !strings.HasPrefix(key, "rk_"+keyMode+"_") {
		return nil, errors.New("Stripe key does not match the configured payment mode")
	}
	secret := setting("STRIPE_WEBHOOK_SECRET")
	origin, err := url.Parse(setting("SOURCEBOUND_PUBLIC_URL"))
	if err != nil || (mode == "live" && origin.Scheme != "https") || origin.Hostname() == "" || origin.User != nil || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" ||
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
		live: mode == "live", key: key, webhookSecret: secret, amount: amount, taxCode: taxCode,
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
	record := storedRecord{ID: orderID, Kind: "order", OrderViewToken: rand.Text(), Snapshot: job.id, Repository: job.repository, Created: time.Now().Unix(), Amount: amount, LuluStatus: fulfillment, Volumes: volumes, Package: packageID, Shipping: quote.shipping, ShippingLevel: quote.shippingLevel, Cost: quote.vendorCost, Destination: quote.destination, Copies: quote.copies, UnitAmounts: quote.unitAmounts, PrintOption: quote.optionLabel, Address: quote.address, ShippingChoices: quote.choices}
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
		r.ShippingChoices = session.Choices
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
	ID      string           `json:"id"`
	URL     string           `json:"url"`
	Choices []quotedShipping `json:"-"`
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
		if quote.address.Street1 != "" {
			customer := url.Values{"name": {quote.address.Name}, "phone": {quote.address.Phone}, "shipping[name]": {quote.address.Name}, "shipping[phone]": {quote.address.Phone}}
			for key, value := range map[string]string{"line1": quote.address.Street1, "line2": quote.address.Street2, "city": quote.address.City, "state": quote.address.State, "postal_code": quote.address.Postcode, "country": quote.address.Country} {
				if value != "" {
					customer.Set("shipping[address]["+key+"]", value)
				}
			}
			id, err := c.createStripeObject(ctx, "/v1/customers", orderID+"-customer", "cus_", customer)
			if err != nil {
				return stripeCheckoutSession{}, err
			}
			values.Set("customer", id)
			values.Set("customer_update[shipping]", "auto")
		}
		values.Set("custom_text[shipping_address][message]", "To change your address, go to the previous page and get a new quote. If you change the address here and the shipping is more expensive, your payment may be rejected.")
	}
	choices := append([]quotedShipping(nil), quote.choices...)
	if len(choices) > 0 {
		if len(choices) > 5 {
			return stripeCheckoutSession{}, errors.New("Stripe supports at most five shipping options")
		}
		type rateResult struct {
			index int
			id    string
			err   error
		}
		results := make(chan rateResult, len(choices))
		for i := range choices {
			choice := choices[i]
			rate := url.Values{"display_name": {choice.Name}, "type": {"fixed_amount"}, "fixed_amount[currency]": {"usd"}, "fixed_amount[amount]": {strconv.FormatInt(choice.Shipping, 10)}}
			if c.taxCode != "" {
				rate.Set("tax_behavior", "exclusive")
				rate.Set("tax_code", "txcd_92010001")
			}
			go func(i int, level string, rate url.Values) {
				id, err := c.createStripeObject(ctx, "/v1/shipping_rates", orderID+"-rate-"+level, "shr_", rate)
				results <- rateResult{i, id, err}
			}(i, choice.Level, rate)
		}
		var rateErr error
		for range choices {
			r := <-results
			if r.err != nil {
				rateErr = r.err
				continue
			}
			choices[r.index].StripeRate = r.id
		}
		if rateErr != nil {
			return stripeCheckoutSession{}, rateErr
		}
		for i, choice := range choices {
			values.Set(fmt.Sprintf("shipping_options[%d][shipping_rate]", i), choice.StripeRate)
		}
	} else if quote.destination != "" {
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
	if resp.StatusCode == http.StatusConflict {
		return stripeCheckoutSession{}, errStripeInFlight
	}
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
	if err != nil || !c.matchesSessionMode(session.ID) || target.Scheme != "https" || target.Host != "checkout.stripe.com" || target.User != nil {
		return stripeCheckoutSession{}, errors.New("Stripe returned an invalid checkout URL")
	}
	session.Choices = choices
	return session, nil
}

func (c *checkoutConfig) createStripeObject(ctx context.Context, path, key, prefix string, values url.Values) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.stripe.com"+path, strings.NewReader(values.Encode()))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(c.key, "")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Idempotency-Key", key)
	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return "", errStripeInFlight
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Stripe %s returned HTTP %d (request %q)", path, resp.StatusCode, resp.Header.Get("Request-Id"))
	}
	var result struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil || !strings.HasPrefix(result.ID, prefix) {
		return "", errors.New("Stripe returned an invalid object")
	}
	return result.ID, nil
}

func (c *checkoutConfig) matchesSessionMode(id string) bool {
	if c.live {
		return strings.HasPrefix(id, "cs_live_")
	}
	return strings.HasPrefix(id, "cs_test_")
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
				ID            string `json:"id"`
				OrderID       string `json:"client_reference_id"`
				PaymentStatus string `json:"payment_status"`
				Currency      string `json:"currency"`
				Subtotal      int64  `json:"amount_subtotal"`
				Total         int64  `json:"amount_total"`
				ShippingCost  *struct {
					Rate string `json:"shipping_rate"`
				} `json:"shipping_cost"`
				Shipping  *stripeShipping `json:"shipping_details"`
				Collected *struct {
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
	if event.Live == jobs.checkout.live && (event.Type == "checkout.session.completed" || event.Type == "checkout.session.async_payment_succeeded") &&
		session.PaymentStatus == "paid" && session.Currency == "usd" && jobs.checkout.matchesSessionMode(session.ID) && session.OrderID != "" {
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
		rate := ""
		if session.ShippingCost != nil {
			rate = session.ShippingCost.Rate
		}
		if err := jobs.recordPaymentWithRate(r.Context(), session.OrderID, session.ID, session.Subtotal,
			details.Shipping, details.Tax, session.Total, address, rate); err != nil {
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
