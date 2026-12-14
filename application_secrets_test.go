package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestApplicationSecretSettings(t *testing.T) {
	base := map[string]string{"SOURCEBOUND_SANDBOX_SECRETS_PARAMETER": "/sourcebound/sandbox/credentials", "SOURCEBOUND_PAYMENTS_ENABLED": "true", "SOURCEBOUND_PUBLIC_URL": "https://example.test"}
	get := func(k string) string { return base[k] }
	const bundle = `{"STRIPE_SECRET_KEY":"rk_test_example","STRIPE_WEBHOOK_SECRET":"whsec_example","LULU_CLIENT_KEY":"lulu-test","LULU_CLIENT_SECRET":"lulu-secret","SOURCEBOUND_ADMIN_PASSWORD":"private-admin-password","SOURCEBOUND_PUBLIC_URL":"https://untrusted.example"}`
	read := func(ctx context.Context, name string) (string, error) {
		if name != "/sourcebound/sandbox/credentials" {
			t.Fatal(name)
		}
		return bundle, nil
	}
	settings, err := settingsWithSecrets(context.Background(), get, read)
	if err != nil {
		t.Fatal(err)
	}
	if settings("STRIPE_SECRET_KEY") != "rk_test_example" || settings("SOURCEBOUND_PUBLIC_URL") != "https://example.test" || settings("SOURCEBOUND_ADMIN_PASSWORD") != "" {
		t.Fatal("credential scope or feature switches were not respected")
	}
	base["SOURCEBOUND_ADMIN_ENABLED"] = "true"
	settings, err = settingsWithSecrets(context.Background(), get, read)
	if err != nil || settings("SOURCEBOUND_ADMIN_PASSWORD") != "private-admin-password" {
		t.Fatal("admin credential was not loaded")
	}
	for _, value := range []string{`not-json-secret-value`, `{"STRIPE_SECRET_KEY":"secret-value"}`} {
		_, err = settingsWithSecrets(context.Background(), get, func(context.Context, string) (string, error) { return value, nil })
		if err == nil || strings.Contains(err.Error(), "secret-value") {
			t.Fatal("missing/invalid secrets did not fail safely")
		}
	}
	delete(base, "SOURCEBOUND_SANDBOX_SECRETS_PARAMETER")
	settings, err = settingsWithSecrets(context.Background(), get, func(context.Context, string) (string, error) { return "", errors.New("must not read") })
	if err != nil || settings("SOURCEBOUND_PUBLIC_URL") != "https://example.test" {
		t.Fatal("local environment fallback failed")
	}
}
