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
	"strconv"
	"strings"
	"time"
)

type checkoutConfig struct {
	key, webhookSecret, origin string
	taxCode                    string
	amount                     int64
	client                     *http.Client
}

func loadCheckout() (*checkoutConfig, error) {
	key := os.Getenv("STRIPE_SECRET_KEY")
	if key == "" {
		return nil, nil
	}
	if !strings.HasPrefix(key, "sk_test_") && !strings.HasPrefix(key, "rk_test_") {
		return nil, errors.New("print checkout requires a Stripe test key")
	}
	secret := os.Getenv("STRIPE_WEBHOOK_SECRET")
	origin, err := url.Parse(os.Getenv("SOURCEBOUND_PUBLIC_URL"))
	if err != nil || origin.Hostname() == "" || origin.User != nil || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" ||
		(origin.Path != "" && origin.Path != "/") ||
		(origin.Scheme != "https" && !(origin.Scheme == "http" && (origin.Hostname() == "localhost" || origin.Hostname() == "127.0.0.1"))) {
		return nil, errors.New("SOURCEBOUND_PUBLIC_URL must be an HTTPS origin or a local HTTP origin")
	}
	amount, err := strconv.ParseInt(os.Getenv("SOURCEBOUND_PRINT_PRICE_CENTS"), 10, 64)
	if err != nil || amount < 50 || amount > 99999999 || !strings.HasPrefix(secret, "whsec_") {
		return nil, errors.New("print checkout requires SOURCEBOUND_PRINT_PRICE_CENTS (50–99999999) and STRIPE_WEBHOOK_SECRET")
	}
	taxCode := os.Getenv("SOURCEBOUND_PRINT_TAX_CODE")
	if taxCode != "" {
		code, valid := strings.CutPrefix(taxCode, "txcd_")
		if len(code) != 8 || !valid || strings.Trim(code, "0123456789") != "" {
			return nil, errors.New("SOURCEBOUND_PRINT_TAX_CODE must be a Stripe product tax code")
		}
	}
	return &checkoutConfig{
		key: key, webhookSecret: secret, amount: amount, taxCode: taxCode,
		origin: origin.Scheme + "://" + origin.Host,
		client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}, nil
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
	orderID := rand.Text()
	if _, err := jobs.db.ExecContext(ctx, `INSERT INTO print_orders (id, repository_id, amount_cents) VALUES (?, ?, ?)`, orderID, job.id, c.amount); err != nil {
		writeJobError(w, err)
		return
	}
	sessionURL, err := c.createSession(ctx, job, orderID)
	if err != nil {
		log.Printf("create Stripe Checkout Session for order %s: %v", orderID, err)
		writeAPIError(w, http.StatusBadGateway, "Could not open Stripe Checkout. Return to the repository page and try again.")
		return
	}
	http.Redirect(w, r, sessionURL, http.StatusSeeOther)
}

func (c *checkoutConfig) createSession(ctx context.Context, job repositoryJob, orderID string) (string, error) {
	page := c.origin + job.apiMessage().GetPermalink()
	values := url.Values{
		"mode":                {"payment"},
		"client_reference_id": {orderID},
		"success_url":         {page + "?checkout=returned"},
		"cancel_url":          {page + "?checkout=cancelled"},
		"shipping_address_collection[allowed_countries][0]": {"US"},
		"line_items[0][quantity]":                           {"1"},
		"line_items[0][price_data][currency]":               {"usd"},
		"line_items[0][price_data][unit_amount]":            {strconv.FormatInt(c.amount, 10)},
		"line_items[0][price_data][product_data][name]":     {"Printed copy of " + job.repository},
		"adaptive_pricing[enabled]":                         {"false"},
	}
	if c.taxCode != "" {
		values.Set("automatic_tax[enabled]", "true")
		values.Set("line_items[0][price_data][tax_behavior]", "exclusive")
		values.Set("line_items[0][price_data][product_data][tax_code]", c.taxCode)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.stripe.com/v1/checkout/sessions", strings.NewReader(values.Encode()))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(c.key, "")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Idempotency-Key", orderID)
	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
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
			return "", fmt.Errorf("Stripe returned HTTP %d (request %q)", resp.StatusCode, resp.Header.Get("Request-Id"))
		}
		return "", fmt.Errorf("Stripe returned HTTP %d (request %q, type %q, code %q, parameter %q)",
			resp.StatusCode, resp.Header.Get("Request-Id"), failure.Error.Type, failure.Error.Code, failure.Error.Param)
	}
	var session struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&session); err != nil {
		return "", err
	}
	target, err := url.Parse(session.URL)
	if err != nil || target.Scheme != "https" || target.Host != "checkout.stripe.com" || target.User != nil {
		return "", errors.New("Stripe returned an invalid checkout URL")
	}
	return session.URL, nil
}

func (jobs *repositoryJobs) stripeWebhookHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil || !validStripeSignature(body, r.Header.Get("Stripe-Signature"), jobs.checkout.webhookSecret, time.Now()) {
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
				Details       *struct {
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
		// The checkout has one tax-exclusive item and no separate shipping charge
		// or discounts. Compare by subtraction to avoid overflowing on invalid totals.
		if details == nil || details.Shipping != 0 || details.Discount != 0 || details.Tax < 0 ||
			session.Subtotal <= 0 || session.Total < session.Subtotal || session.Total-session.Subtotal != details.Tax {
			writeAPIError(w, http.StatusBadRequest, "Unexpected Stripe Checkout totals.")
			return
		}
		_, err := jobs.db.ExecContext(r.Context(), `
			UPDATE print_orders SET paid_at = unixepoch(), stripe_session_id = ?, tax_cents = ?, total_cents = ?
			WHERE id = ? AND amount_cents = ? AND paid_at IS NULL`,
			session.ID, details.Tax, session.Total, session.OrderID, session.Subtotal)
		if err != nil {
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
