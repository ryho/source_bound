package checkout

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	apiv1 "sourcebound/api/v1"
	awspkg "sourcebound/internal/aws"
	fulfillmentpkg "sourcebound/internal/fulfillment"
	printingpkg "sourcebound/internal/printing"
	snapshotpkg "sourcebound/internal/snapshot"
)

var ErrStripeInFlight = errors.New("Stripe is still processing the idempotent request")

type CheckoutConfig struct {
	Live                       bool
	Key, WebhookSecret, Origin string
	TaxCode                    string
	Amount                     int64
	MarginCents, ReserveBPS    int64
	Client                     *http.Client
	Lulu                       *fulfillmentpkg.LuluConfig
}

func LoadCheckoutSettings(setting func(string) string) (*CheckoutConfig, error) {
	key := setting("STRIPE_SECRET_KEY")
	if key == "" {
		return nil, nil
	}
	mode, err := awspkg.PaymentMode(setting)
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
	c := &CheckoutConfig{
		Live: mode == "live", Key: key, WebhookSecret: secret, Amount: amount, TaxCode: taxCode,
		Origin: origin.Scheme + "://" + origin.Host,
		Client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}
	c.MarginCents, c.ReserveBPS = 500, 290
	for key, target := range map[string]*int64{"SOURCEBOUND_PRINT_MARGIN_CENTS": &c.MarginCents, "SOURCEBOUND_PAYMENT_RESERVE_BPS": &c.ReserveBPS} {
		if value := setting(key); value != "" {
			parsed, e := strconv.ParseInt(value, 10, 64)
			if e != nil || parsed < 0 || (key == "SOURCEBOUND_PRINT_MARGIN_CENTS" && parsed > 100000) || (key == "SOURCEBOUND_PAYMENT_RESERVE_BPS" && parsed > 2500) {
				return nil, errors.New("Invalid print pricing configuration: " + key)
			}
			*target = parsed
		}
	}
	c.Lulu, err = fulfillmentpkg.LoadLuluSettings(c.Client, setting)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func CheckoutVolumes(form *apiv1.PrintRequest, count int) ([]int, error) {
	if count == 0 {
		return []int{}, nil
	}
	switch form.Selection {
	case "first":
		return []int{1}, nil
	case "all":
		volumes := make([]int, count)
		for i := range volumes {
			volumes[i] = i + 1
		}
		return volumes, nil
	case "selected":
		values := form.Volume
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
	ID      string                       `json:"id"`
	URL     string                       `json:"url"`
	Choices []printingpkg.QuotedShipping `json:"-"`
}

func (c *CheckoutConfig) CreateSession(ctx context.Context, job snapshotpkg.Job, orderID, viewToken string, volumes []int, quote printingpkg.PrintQuote) (stripeCheckoutSession, error) {
	page := c.Origin + "/checkout.html?id=" + job.Id
	country := quote.Address.Country
	if country == "" {
		country = "US"
	}
	if !printingpkg.SupportsShippingCountry(country) {
		return stripeCheckoutSession{}, errors.New("Unsupported shipping country")
	}
	values := url.Values{
		"mode":                {"payment"},
		"client_reference_id": {orderID},
		"success_url":         {c.Origin + "/order.html?id=" + url.QueryEscape(orderID) + "#token=" + url.QueryEscape(viewToken)},
		"cancel_url":          {page},
		"shipping_address_collection[allowed_countries][0]": {country},
		"adaptive_pricing[enabled]":                         {"true"},
	}
	if c.Lulu != nil {
		values.Set("phone_number_collection[enabled]", "true")
	}
	if c.TaxCode != "" {
		values.Set("automatic_tax[enabled]", "true")
	}
	if quote.SessionExpires > 0 {
		values.Set("expires_at", strconv.FormatInt(quote.SessionExpires, 10))
	}
	if quote.Destination != "" {
		if quote.Address.Street1 != "" {
			customer := url.Values{"name": {quote.Address.Name}, "phone": {quote.Address.Phone}, "shipping[name]": {quote.Address.Name}, "shipping[phone]": {quote.Address.Phone}}
			for key, value := range map[string]string{"line1": quote.Address.Street1, "line2": quote.Address.Street2, "city": quote.Address.City, "state": quote.Address.State, "postal_code": quote.Address.Postcode, "country": quote.Address.Country} {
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
	choices := append([]printingpkg.QuotedShipping(nil), quote.Choices...)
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
			if c.TaxCode != "" {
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
	} else if quote.Destination != "" {
		const rate = "shipping_options[0][shipping_rate_data]"
		shippingLabel := "Standard shipping"
		if quote.ShippingName != "" {
			shippingLabel = quote.ShippingName
		}
		values.Set(rate+"[display_name]", shippingLabel)
		values.Set(rate+"[type]", "fixed_amount")
		values.Set(rate+"[fixed_amount][currency]", "usd")
		values.Set(rate+"[fixed_amount][amount]", strconv.FormatInt(quote.Shipping, 10))
		if c.TaxCode != "" {
			values.Set(rate+"[tax_behavior]", "exclusive")
			values.Set(rate+"[tax_code]", "txcd_92010001")
		}
	}
	for i := range max(1, len(volumes)) {
		line := fmt.Sprintf("line_items[%d]", i)
		title := "Printed copy of " + job.Repository
		if len(volumes) > 0 {
			title += fmt.Sprintf(" · Volume %d", volumes[i])
		}
		if quote.OptionLabel != "" {
			title += " · " + quote.OptionLabel
		}
		values.Set(line+"[quantity]", strconv.Itoa(max(1, quote.Copies)))
		values.Set(line+"[price_data][currency]", "usd")
		unit := c.Amount
		if len(quote.UnitAmounts) > i {
			unit = quote.UnitAmounts[i]
		}
		values.Set(line+"[price_data][unit_amount]", strconv.FormatInt(unit, 10))
		values.Set(line+"[price_data][product_data][name]", title)
		if c.TaxCode != "" {
			values.Set(line+"[price_data][tax_behavior]", "exclusive")
			values.Set(line+"[price_data][product_data][tax_code]", c.TaxCode)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.stripe.com/v1/checkout/sessions", strings.NewReader(values.Encode()))
	if err != nil {
		return stripeCheckoutSession{}, err
	}
	req.SetBasicAuth(c.Key, "")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Idempotency-Key", orderID)
	resp, err := c.Client.Do(req)
	if err != nil {
		return stripeCheckoutSession{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return stripeCheckoutSession{}, ErrStripeInFlight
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
	if err != nil || !c.MatchesSessionMode(session.ID) || target.Scheme != "https" || target.Host != "checkout.stripe.com" || target.User != nil {
		return stripeCheckoutSession{}, errors.New("Stripe returned an invalid checkout URL")
	}
	session.Choices = choices
	return session, nil
}

func (c *CheckoutConfig) createStripeObject(ctx context.Context, path, key, prefix string, values url.Values) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.stripe.com"+path, strings.NewReader(values.Encode()))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(c.Key, "")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Idempotency-Key", key)
	resp, err := c.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return "", ErrStripeInFlight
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

func (c *CheckoutConfig) MatchesSessionMode(id string) bool {
	if c.Live {
		return strings.HasPrefix(id, "cs_live_")
	}
	return strings.HasPrefix(id, "cs_test_")
}

func ValidStripeSignature(body []byte, header, secret string, now time.Time) bool {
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
