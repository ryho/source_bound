package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestDynamoContactForm(t *testing.T) {
	endpoint := os.Getenv("SOURCEBOUND_TEST_DYNAMODB_ENDPOINT")
	if endpoint == "" {
		t.Skip("DynamoDB Local endpoint not configured")
	}
	t.Setenv("SOURCEBOUND_DYNAMODB_ENDPOINT", endpoint)
	t.Setenv("SOURCEBOUND_DYNAMODB_TABLE", "sourcebound-contact-test-"+rand.Text())
	store, err := openDynamo(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	jobs := &repositoryJobs{store: store}
	order := rand.Text()
	deliveries := 0
	const topic = "arn:aws:sns:us-east-1:123456789012:contact"
	publish := func(_ context.Context, target, subject, body string) error {
		deliveries++
		if target != topic || subject != "Source Bound - Contact message" ||
			!strings.Contains(body, "sender@example.test") ||
			!strings.Contains(body, "Order reference: "+order) {
			t.Fatalf("unexpected notification: %q %q %q", target, subject, body)
		}
		return nil
	}
	post := func(message contactMessage) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/contact", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		jobs.receiveContact(resp, req, topic, publish)
		return resp
	}
	message := contactMessage{Email: "sender@example.test", Order: order, Message: "Can you help with this order?", Website: "spam"}
	if resp := post(message); resp.Code != http.StatusNoContent || deliveries != 0 {
		t.Fatalf("honeypot submission reached delivery: %d, %d", resp.Code, deliveries)
	}
	message.Website = ""
	for range 3 {
		if resp := post(message); resp.Code != http.StatusNoContent {
			t.Fatalf("valid message rejected: %d %s", resp.Code, resp.Body)
		}
	}
	if resp := post(message); resp.Code != http.StatusTooManyRequests || resp.Header().Get("Retry-After") == "" || deliveries != 3 {
		t.Fatalf("message quota was not enforced: %d, %d", resp.Code, deliveries)
	}
}
