package app

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sourcebound/internal/testutil"
	"strings"
	"testing"
	"time"

	checkoutpkg "sourcebound/internal/checkout"
	editionpkg "sourcebound/internal/edition"
	licensepkg "sourcebound/internal/license"
	storepkg "sourcebound/internal/store"
)

func TestDynamoCheckoutAndWebhookHTTP(t *testing.T) {
	endpoint := os.Getenv("SOURCEBOUND_TEST_DYNAMODB_ENDPOINT")
	if endpoint == "" {
		t.Skip("DynamoDB Local endpoint not configured")
	}
	t.Setenv("SOURCEBOUND_DYNAMODB_ENDPOINT", endpoint)
	t.Setenv("SOURCEBOUND_DYNAMODB_TABLE", "sourcebound-tests")
	ctx := context.Background()
	store, err := storepkg.OpenDynamo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := storepkg.StoredRecord{ID: rand.Text(), Kind: "snapshot", Repository: "test/checkout", Status: "ready", Created: time.Now().Unix(), Options: editionpkg.EditionOptions{Mode: editionpkg.FullEdition}, PrintPages: []int{40, 52, 60}, License: licensepkg.LicenseAssessment{Status: licensepkg.LicenseCandidate, ID: "Unlicense", ExactRootMatch: true, NoticesIncluded: true}}
	if err := store.Put(ctx, &snapshot); err != nil {
		t.Fatal(err)
	}
	const secret = "whsec_dynamo_test"
	var orderID, viewToken string
	jobs := &application{store: store, enforceLicense: true, checkout: &checkoutpkg.CheckoutConfig{Origin: "http://localhost:8080", Amount: 2450, WebhookSecret: secret, Client: &http.Client{Transport: testutil.RoundTripper(func(r *http.Request) (*http.Response, error) {
		if err := r.ParseForm(); err != nil {
			return nil, err
		}
		orderID = r.Form.Get("client_reference_id")
		if orderID == "" || r.Header.Get("Idempotency-Key") != orderID {
			t.Fatal("missing order idempotency key")
		}
		success, err := url.Parse(r.Form.Get("success_url"))
		if err != nil {
			t.Fatal(err)
		}
		fragment, err := url.ParseQuery(success.Fragment)
		if err != nil {
			t.Fatal(err)
		}
		viewToken = fragment.Get("token")
		if !validOrderCredential(viewToken) || viewToken == orderID || success.Query().Get("id") != orderID {
			t.Fatal("Stripe return link lacks a separate private order credential")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"cs_test_dynamo","url":"https://checkout.stripe.com/c/pay/test"}`)), Header: make(http.Header)}, nil
	})}}}
	handler := apiHandler(jobs)
	request := httptest.NewRequest("POST", "/repositories/"+snapshot.ID+"/checkout", strings.NewReader("selection=selected&volume=1&volume=3"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != 303 {
		t.Fatalf("checkout: %d %s", response.Code, response.Body.String())
	}
	saved, err := store.Get(ctx, "order", orderID)
	if err != nil || saved.Amount != 4900 || len(saved.Volumes) != 2 || saved.Volumes[1] != 3 {
		t.Fatalf("selection not persisted: %+v %v", saved, err)
	}
	send := func(subtotal int, valid bool) int {
		body := fmt.Sprintf(`{"type":"checkout.session.completed","data":{"object":{"id":"cs_test_dynamo","client_reference_id":%q,"payment_status":"paid","currency":"usd","amount_subtotal":%d,"amount_total":%d,"total_details":{"amount_tax":0,"amount_shipping":0,"amount_discount":0}}}}`, orderID, subtotal, subtotal)
		req := httptest.NewRequest("POST", "/v1/stripe/webhook", strings.NewReader(body))
		if valid {
			stamp := time.Now().Unix()
			mac := hmac.New(sha256.New, []byte(secret))
			fmt.Fprintf(mac, "%d.%s", stamp, body)
			req.Header.Set("Stripe-Signature", fmt.Sprintf("t=%d,v1=%x", stamp, mac.Sum(nil)))
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res.Code
	}
	if code := send(4900, false); code != 400 {
		t.Fatalf("unsigned event accepted: %d", code)
	}
	if code := send(4800, true); code != 204 {
		t.Fatalf("mismatch response: %d", code)
	}
	saved, _ = store.Get(ctx, "order", orderID)
	if saved.Paid != 0 {
		t.Fatal("wrong amount marked paid")
	}
	if code := send(4900, true); code != 204 {
		t.Fatalf("payment: %d", code)
	}
	paid, err := store.Get(ctx, "order", orderID)
	if err != nil || paid.Paid == 0 || paid.Total != 4900 {
		t.Fatalf("payment not persisted: %+v %v", paid, err)
	}
	if code := send(4900, true); code != 204 {
		t.Fatalf("replay: %d", code)
	}
	replayed, _ := store.Get(ctx, "order", orderID)
	if replayed.Version != paid.Version {
		t.Fatal("webhook replay changed order")
	}
	fresh, err := storepkg.OpenDynamo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	reopened := &application{store: fresh}
	if err := fresh.Update(ctx, "order", orderID, func(order *storepkg.StoredRecord) error {
		order.LuluPaidCents = 1234
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	otherOrder := storepkg.StoredRecord{ID: rand.Text(), Kind: "order", OrderViewToken: rand.Text()}
	if err := fresh.Put(ctx, &otherOrder); err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct{ id, token string }{
		{orderID, ""}, {orderID, orderID}, {orderID, otherOrder.OrderViewToken}, {otherOrder.ID, viewToken},
	} {
		res := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/v1/orders/"+check.id, nil)
		if check.token != "" {
			req.Header.Set("Authorization", "Bearer "+check.token)
		}
		apiHandler(reopened).ServeHTTP(res, req)
		if res.Code != http.StatusNotFound {
			t.Fatalf("private order was accessible without its token: %d", res.Code)
		}
	}
	res := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/v1/orders/"+orderID, nil)
	req.Header.Set("Authorization", "Bearer "+viewToken)
	apiHandler(reopened).ServeHTTP(res, req)
	if res.Code != 200 || !strings.Contains(res.Body.String(), "Payment received") {
		t.Fatalf("order after reopen: %d %s", res.Code, res.Body.String())
	}
	if strings.Contains(res.Body.String(), "LuluPaid") || strings.Contains(res.Body.String(), "VendorCost") ||
		strings.Contains(res.Body.String(), "$12.34") || strings.Contains(res.Body.String(), viewToken) {
		t.Fatal("order response exposed internal data")
	}
}
