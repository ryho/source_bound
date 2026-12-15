package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

type quoteArtifacts struct{ files map[string][]byte }

func (a quoteArtifacts) put(_ context.Context, key string, data []byte) error {
	a.files[key] = data
	return nil
}
func (a quoteArtifacts) get(_ context.Context, key string) ([]byte, error) {
	if data, ok := a.files[key]; ok {
		return data, nil
	}
	return []byte("%PDF-fixture"), nil
}
func (quoteArtifacts) downloadURL(_ context.Context, key string) (string, error) {
	return "https://example.test/" + key, nil
}

func TestDynamoPrintQuoteCheckoutAndFulfillment(t *testing.T) {
	endpoint := os.Getenv("SOURCEBOUND_TEST_DYNAMODB_ENDPOINT")
	if endpoint == "" {
		t.Skip("DynamoDB Local endpoint not configured")
	}
	t.Setenv("SOURCEBOUND_DYNAMODB_ENDPOINT", endpoint)
	t.Setenv("SOURCEBOUND_DYNAMODB_TABLE", "sourcebound-tests")
	ctx := context.Background()
	store, err := openDynamo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := storedRecord{ID: rand.Text(), Kind: "snapshot", Repository: "test/options", Status: "ready", Created: time.Now().Unix(), PrintPages: []int{748, 340}, Prefix: "fixture", License: licenseAssessment{Status: licenseCandidate, ID: "Unlicense", ExactRootMatch: true, NoticesIncluded: true}}
	if err := store.put(ctx, &snapshot); err != nil {
		t.Fatal(err)
	}
	checkoutCalls, submissions := 0, 0
	var charged int64
	const sku = "0850X1100BWSTDCW060UW444GXX"
	client := &http.Client{Transport: dynamoCheckoutTransport(func(r *http.Request) (*http.Response, error) {
		status, body := 200, `{"access_token":"token"}`
		switch r.URL.Path {
		case "/cover-dimensions/":
			status, body = 201, `{"width":"1490.000","height":"918.000","unit":"pt"}`
		case "/shipping-options/":
			body = `[{"level":"GROUND_HD","currency":"USD","cost_excl_tax":10.00,"carrier_service_name":"Ground"}]`
		case "/print-job-cost-calculations/":
			var p struct {
				Items []luluQuoteItem `json:"line_items"`
			}
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				t.Fatal(err)
			}
			for _, item := range p.Items {
				if item.PackageID != sku || item.Quantity != 2 {
					t.Fatalf("wrong quote options: %+v", item)
				}
			}
			status, body = 201, `{"currency":"USD","total_cost_incl_tax":"85.00","line_item_costs":[{"total_cost_incl_tax":"50.00"},{"total_cost_incl_tax":"20.00"}],"shipping_cost":{"total_cost_excl_tax":"10.00"}}`
		case "/v1/tax/calculations":
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			var amount int64
			for i := 0; i < 2; i++ {
				n, _ := strconv.ParseInt(r.Form.Get(fmt.Sprintf("line_items[%d][amount]", i)), 10, 64)
				amount += n
			}
			body = fmt.Sprintf(`{"currency":"usd","amount_total":%d,"tax_amount_exclusive":123}`, amount+1000+123)
		case "/v1/checkout/sessions":
			checkoutCalls++
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				prefix := fmt.Sprintf("line_items[%d]", i)
				if r.Form.Get(prefix+"[quantity]") != "2" {
					t.Fatal("lost copies")
				}
				n, _ := strconv.ParseInt(r.Form.Get(prefix+"[price_data][unit_amount]"), 10, 64)
				charged += n * 2
			}
			body = `{"id":"cs_test_options","url":"https://checkout.stripe.com/c/pay/test"}`
		case "/print-jobs/":
			var job luluPrintJob
			if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
				t.Fatal(err)
			}
			if len(job.LineItems) != 2 || job.ShippingLevel != "GROUND_HD" {
				t.Fatal("wrong fulfillment selection")
			}
			for _, item := range job.LineItems {
				if item.Quantity != 2 || item.Printable.PackageID != sku || !strings.HasSuffix(item.Printable.Cover.URL, hardcoverCoverName+".pdf") {
					t.Fatalf("wrong fulfillment options: %+v", item)
				}
			}
			submissions++
			status, body = 201, `{"id":99999}`
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	c := &checkoutConfig{key: "rk_test_fixture", origin: "http://localhost:8080", webhookSecret: "whsec_options", taxCode: "txcd_35010000", amount: 2450, marginCents: 500, reserveBPS: 500, client: client, lulu: &luluConfig{client: client, packageID: paperbackPackage, s3Artifacts: true}}
	artifacts := quoteArtifacts{files: map[string][]byte{}}
	for i, pages := range snapshot.PrintPages {
		cover, err := renderPaperbackCover(repositoryEdition{repository: snapshot.Repository, sha: "fixture"}, i+1, len(snapshot.PrintPages), pages)
		if err != nil {
			t.Fatal(err)
		}
		artifacts.files[artifactKey(snapshot.Prefix, i+1, "cover")] = cover
	}
	jobs := &repositoryJobs{store: store, checkout: c, artifacts: artifacts, enforceLicense: true}
	handler := apiHandler(jobs)
	form := url.Values{"selection": {"all"}, "copies": {"2"}, "print_option": {"hardcover-gloss"}, "shipping_name": {"Sandbox Test"}, "shipping_phone": {"+12025550123"}, "shipping_line1": {"Test Street"}, "shipping_city": {"Atlanta"}, "shipping_state": {"GA"}, "shipping_zip": {"30309"}}
	post := func(path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest("POST", path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Origin", c.origin)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	estimateForm := url.Values{"selection": {"all"}, "copies": {"2"}, "print_option": {"hardcover-gloss"}}
	estimateResponse := post("/v1/repositories/"+snapshot.ID+"/book-estimate", estimateForm.Encode())
	if estimateResponse.Code != 200 {
		t.Fatalf("address-free estimate: %d %s", estimateResponse.Code, estimateResponse.Body.String())
	}
	var estimate struct {
		Estimated bool  `json:"estimated"`
		Books     int64 `json:"booksCents"`
	}
	if err := json.Unmarshal(estimateResponse.Body.Bytes(), &estimate); err != nil || !estimate.Estimated || estimate.Books <= 7000 {
		t.Fatalf("invalid book preview: %s", estimateResponse.Body.String())
	}
	response := post("/v1/repositories/"+snapshot.ID+"/quote", form.Encode())
	if response.Code != 200 {
		t.Fatalf("quote: %d %s", response.Code, response.Body.String())
	}
	var quote struct {
		ID    string `json:"quoteId"`
		Books int64  `json:"booksCents"`
		Total int64  `json:"totalCents"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &quote); err != nil {
		t.Fatal(err)
	}
	if quote.Books+1000 <= 8500+2000 || quote.Total != quote.Books+1000+123 {
		t.Fatalf("underpriced or inconsistent quote: %+v", quote)
	}
	orderID, _, ok := strings.Cut(quote.ID, ".")
	if !ok || orderID == quote.ID {
		t.Fatal("quote token must have its own secret")
	}
	if result := post("/repositories/"+snapshot.ID+"/checkout", url.Values{"quote_id": {orderID}}.Encode()); result.Code != 404 {
		t.Fatalf("order ID alone authorized checkout: %d", result.Code)
	}
	for range 2 {
		response = post("/repositories/"+snapshot.ID+"/checkout", url.Values{"quote_id": {quote.ID}, "amount": {"1"}, "copies": {"10"}, "print_option": {"standard-matte"}}.Encode())
		if response.Code != 303 {
			t.Fatalf("checkout: %d %s", response.Code, response.Body.String())
		}
	}
	if checkoutCalls != 1 || charged != quote.Books {
		t.Fatalf("quoted price changed or duplicate Stripe session: calls=%d charged=%d", checkoutCalls, charged)
	}
	body := fmt.Sprintf(`{"type":"checkout.session.completed","data":{"object":{"id":"cs_test_options","client_reference_id":%q,"payment_status":"paid","currency":"usd","amount_subtotal":%d,"amount_total":%d,"total_details":{"amount_tax":123,"amount_shipping":1000,"amount_discount":0},"customer_details":{"email":"sandbox@example.com","phone":"+12025550123"},"shipping_details":{"name":"Sandbox Test","address":{"line1":"Test Street","city":"Atlanta","state":"GA","postal_code":"30309","country":"US"}}}}}`, orderID, quote.Books, quote.Total)
	for range 2 {
		request := httptest.NewRequest("POST", "/v1/stripe/webhook", strings.NewReader(body))
		stamp := time.Now().Unix()
		mac := hmac.New(sha256.New, []byte(c.webhookSecret))
		fmt.Fprintf(mac, "%d.%s", stamp, body)
		request.Header.Set("Stripe-Signature", fmt.Sprintf("t=%d,v1=%x", stamp, mac.Sum(nil)))
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, request)
		if res.Code != 204 {
			t.Fatalf("webhook: %d %s", res.Code, res.Body.String())
		}
		if err := jobs.fulfillNext(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if submissions != 1 {
		t.Fatalf("duplicate fulfillment: %d", submissions)
	}
	if err := store.update(ctx, "order", orderID, func(saved *storedRecord) error { saved.QuoteExpires = time.Now().Add(-time.Hour).Unix(); return nil }); err != nil {
		t.Fatal(err)
	}
	if result := post("/repositories/"+snapshot.ID+"/checkout", url.Values{"quote_id": {quote.ID}}.Encode()); result.Code != 409 {
		t.Fatal("expired or paid quote reused")
	}
}
