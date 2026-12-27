package checkout_test

import (
	"context"
	"testing"

	awspkg "sourcebound/internal/aws"
	checkoutpkg "sourcebound/internal/checkout"
	fulfillmentpkg "sourcebound/internal/fulfillment"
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
	if _, err := awspkg.SettingsWithSecrets(context.Background(), get, read); err == nil {
		t.Fatal("live payments started without a live credential reference")
	}
	settings["SOURCEBOUND_LIVE_SECRETS_PARAMETER"] = "/sourcebound/live/credentials"
	loaded, err := awspkg.SettingsWithSecrets(context.Background(), get, read)
	if err != nil {
		t.Fatal(err)
	}
	live, err := checkoutpkg.LoadCheckoutSettings(loaded)
	if err != nil || !live.Live || live.Lulu.ApiOrigin() != fulfillmentpkg.LuluLive || live.MatchesSessionMode("cs_test_example") {
		t.Fatalf("live checkout mode misconfigured: %v", err)
	}
	settings["SOURCEBOUND_SANDBOX_SECRETS_PARAMETER"] = "/sourcebound/sandbox/credentials"
	if _, err := awspkg.SettingsWithSecrets(context.Background(), get, read); err == nil {
		t.Fatal("live stack accepted a sandbox credential reference")
	}
	settings["STRIPE_SECRET_KEY"] = "rk_test_example"
	if _, err := checkoutpkg.LoadCheckoutSettings(get); err == nil {
		t.Fatal("live checkout accepted a sandbox key")
	}
	settings["SOURCEBOUND_PAYMENT_MODE"] = "sandbox"
	settings["STRIPE_SECRET_KEY"] = "rk_live_example"
	if _, err := checkoutpkg.LoadCheckoutSettings(get); err == nil {
		t.Fatal("sandbox checkout accepted a live key")
	}
}
