package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLiveCredentialIsolation(t *testing.T) {
	settings := map[string]string{
		"SOURCEBOUND_PAYMENT_MODE": "live", "SOURCEBOUND_PAYMENTS_ENABLED": "true",
		"SOURCEBOUND_PUBLIC_URL": "https://live.example.test", "SOURCEBOUND_PRINT_PRICE_CENTS": "2450",
		"SOURCEBOUND_S3_BUCKET": "live-artifacts",
	}
	get := func(key string) string { return settings[key] }
	read := func(_ context.Context, path string) (string, error) {
		if path != "/sourcebound/live/credentials" {
			t.Fatalf("unexpected credential source %q", path)
		}
		return `{"STRIPE_SECRET_KEY":"rk_live_example","STRIPE_WEBHOOK_SECRET":"whsec_example","LULU_CLIENT_KEY":"example","LULU_CLIENT_SECRET":"example-secret"}`, nil
	}
	if _, err := settingsWithSecrets(context.Background(), get, read); err == nil {
		t.Fatal("live payments started without a live credential reference")
	}
	settings["SOURCEBOUND_LIVE_SECRETS_PARAMETER"] = "/sourcebound/live/credentials"
	loaded, err := settingsWithSecrets(context.Background(), get, read)
	if err != nil {
		t.Fatal(err)
	}
	live, err := loadCheckoutSettings(loaded)
	if err != nil || !live.live || live.lulu.apiOrigin() != luluLive || live.matchesSessionMode("cs_test_example") {
		t.Fatalf("live checkout mode misconfigured: %v", err)
	}
	settings["SOURCEBOUND_SANDBOX_SECRETS_PARAMETER"] = "/sourcebound/sandbox/credentials"
	if _, err := settingsWithSecrets(context.Background(), get, read); err == nil {
		t.Fatal("live stack accepted a sandbox credential reference")
	}
	settings["STRIPE_SECRET_KEY"] = "rk_test_example"
	if _, err := loadCheckoutSettings(get); err == nil {
		t.Fatal("live checkout accepted a sandbox key")
	}
	settings["SOURCEBOUND_PAYMENT_MODE"] = "sandbox"
	settings["STRIPE_SECRET_KEY"] = "rk_live_example"
	if _, err := loadCheckoutSettings(get); err == nil {
		t.Fatal("sandbox checkout accepted a live key")
	}
}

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
		config := &checkoutConfig{live: tc.live, webhookSecret: "whsec_example"}
		jobs := &repositoryJobs{checkout: config}
		body := fmt.Sprintf(`{"type":"checkout.session.completed","livemode":%t,"data":{"object":{"id":%q,"client_reference_id":"example","currency":"usd","payment_status":"paid"}}}`, tc.eventLive, tc.sessionID)
		stamp := time.Now().Unix()
		mac := hmac.New(sha256.New, []byte(config.webhookSecret))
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
