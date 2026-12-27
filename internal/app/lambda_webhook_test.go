package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"

	checkoutpkg "sourcebound/internal/checkout"
)

func TestLambdaPreservesSignedStripeBody(t *testing.T) {
	const body = "{\"type\":\"test.diagnostic\",\"livemode\":false,\"description\":\"café\"}\n"
	const secret = "whsec_lambda_fixture"
	stamp := time.Now().Unix()
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d.%s", stamp, body)
	signature := fmt.Sprintf("t=%d,v1=%x", stamp, mac.Sum(nil))
	jobs := &application{checkout: &checkoutpkg.CheckoutConfig{WebhookSecret: secret}}
	handler := newLambdaHandler(jobs, apiHandler(jobs))
	for _, encoded := range []bool{false, true} {
		payload := body
		if encoded {
			payload = base64.StdEncoding.EncodeToString([]byte(body))
		}
		event := events.APIGatewayV2HTTPRequest{Version: "2.0", RawPath: "/v1/stripe/webhook", Headers: map[string]string{"stripe-signature": signature, "content-type": "application/json"}, Body: payload, IsBase64Encoded: encoded, RequestContext: events.APIGatewayV2HTTPRequestContext{DomainName: "example.test", HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: "POST", Path: "/v1/stripe/webhook"}}}
		raw, _ := json.Marshal(event)
		out, err := handler(context.Background(), raw)
		if err != nil {
			t.Fatal(err)
		}
		if response := out.(events.APIGatewayV2HTTPResponse); response.StatusCode != 204 {
			t.Fatalf("base64=%t: %d %s", encoded, response.StatusCode, response.Body)
		}
	}
}
