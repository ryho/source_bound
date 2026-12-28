package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"net/http"
	"net/http/httptest"
	storepkg "sourcebound/internal/store"
	"sourcebound/internal/testutil"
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

func TestAdaptivePricingWebhookUsesUSD(t *testing.T) {
	order := storepkg.StoredRecord{ID: "example", OrderViewToken: strings.Repeat("A", 26), Kind: "order", Version: 1, Amount: 2066, Shipping: 522, Session: "cs_test_example"}
	client := &http.Client{Transport: testutil.RoundTripper(func(r *http.Request) (*http.Response, error) {
		switch r.Header.Get("X-Amz-Target") {
		case "DynamoDB_20120810.GetItem":
			raw, _ := json.Marshal(order)
			return testutil.JSONResponse(200, fmt.Sprintf(`{"Item":{"data":{"S":%q},"version":{"N":"1"}}}`, raw)), nil
		case "DynamoDB_20120810.PutItem":
			var put struct{ Item map[string]struct{ S string } }
			if err := json.NewDecoder(r.Body).Decode(&put); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(put.Item["data"].S), &order); err != nil {
				t.Fatal(err)
			}
			return testutil.JSONResponse(200, "{}"), nil
		default:
			t.Fatal("unexpected request")
			return nil, nil
		}
	})}
	jobs := &application{checkout: &checkoutpkg.CheckoutConfig{WebhookSecret: "whsec_example"}, store: &storepkg.DynamoStore{Table: "orders", Client: dynamodb.New(dynamodb.Options{Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""), HTTPClient: client})}}
	body := `{"type":"checkout.session.completed","data":{"object":{"id":"cs_test_example","client_reference_id":"example","payment_status":"paid","currency":"usd","amount_subtotal":2066,"amount_total":2711,"total_details":{"amount_tax":123,"amount_shipping":522,"amount_discount":0},"presentment_details":{"presentment_currency":"gbp","presentment_amount":2204}}}}`
	stamp := time.Now().Unix()
	mac := hmac.New(sha256.New, []byte(jobs.checkout.WebhookSecret))
	fmt.Fprintf(mac, "%d.%s", stamp, body)
	req := httptest.NewRequest("POST", "/v1/stripe/webhook", strings.NewReader(body))
	req.Header.Set("Stripe-Signature", fmt.Sprintf("t=%d,v1=%x", stamp, mac.Sum(nil)))
	resp := httptest.NewRecorder()
	jobs.stripeWebhookHTTP(resp, req)
	if resp.Code != 204 || order.Paid == 0 || order.Total != 2711 || order.Tax != 123 || order.Shipping != 522 || order.LocalPayment() != "GBP 22.04" {
		t.Fatal("expected the original USD amounts for the paid order")
	}

	order.ID = strings.Repeat("B", 26)
	req = httptest.NewRequest("GET", "/v1/orders/"+order.ID, nil)
	req.Header.Set("Authorization", "Bearer "+order.OrderViewToken)
	resp = httptest.NewRecorder()
	apiHandler(jobs).ServeHTTP(resp, req)
	if resp.Code != 200 || !strings.Contains(resp.Body.String(), `"localPayment":"GBP 22.04"`) || !strings.Contains(resp.Body.String(), `"total":"$27.11"`) {
		t.Fatal("order page needs both totals")
	}
}
