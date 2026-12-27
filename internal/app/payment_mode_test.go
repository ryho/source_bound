package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	checkoutpkg "sourcebound/internal/checkout"
)

func TestStripeWebhookModeIsolation(t *testing.T) {
	for _, tc := range []struct {
		live, eventLive bool
		sessionID       string
		want            int
	}{
		{true, false, "cs_test_example", 204},
		{false, true, "cs_live_example", 204},
		{true, true, "cs_test_example", 204},
		// A matching live event reaches the payment validator, which rejects
		// this deliberately incomplete fixture before doing any order writes.
		{true, true, "cs_live_example", 400},
	} {
		config := &checkoutpkg.CheckoutConfig{Live: tc.live, WebhookSecret: "whsec_example"}
		jobs := &application{checkout: config}
		body := fmt.Sprintf(`{"type":"checkout.session.completed","livemode":%t,"data":{"object":{"id":%q,"client_reference_id":"example","currency":"usd","payment_status":"paid"}}}`, tc.eventLive, tc.sessionID)
		stamp := time.Now().Unix()
		mac := hmac.New(sha256.New, []byte(config.WebhookSecret))
		fmt.Fprintf(mac, "%d.%s", stamp, body)
		req := httptest.NewRequest(http.MethodPost, "/v1/stripe/webhook", strings.NewReader(body))
		req.Header.Set("Stripe-Signature", fmt.Sprintf("t=%d,v1=%x", stamp, mac.Sum(nil)))
		resp := httptest.NewRecorder()
		jobs.stripeWebhookHTTP(resp, req)
		if resp.Code != tc.want {
			t.Fatalf("live=%t event=%t session=%s: got %d, want %d", tc.live, tc.eventLive, tc.sessionID, resp.Code, tc.want)
		}
	}
}
