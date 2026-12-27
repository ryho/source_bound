package app

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sourcebound/internal/testutil"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"google.golang.org/protobuf/encoding/protojson"

	apiv1 "sourcebound/api/v1"
	checkoutpkg "sourcebound/internal/checkout"
	coverpkg "sourcebound/internal/cover"
	fulfillmentpkg "sourcebound/internal/fulfillment"
	licensepkg "sourcebound/internal/license"
	sourcepkg "sourcebound/internal/source"
	storepkg "sourcebound/internal/store"
)

type quoteArtifacts struct{ files map[string][]byte }

func (a quoteArtifacts) Put(_ context.Context, key string, data []byte) error {
	a.files[key] = data
	return nil
}

func (a quoteArtifacts) Get(_ context.Context, key string) ([]byte, error) {
	if data, ok := a.files[key]; ok {
		return data, nil
	}
	return []byte("%PDF-fixture"), nil
}

func (quoteArtifacts) DownloadURL(_ context.Context, key string) (string, error) {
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
	store, err := storepkg.OpenDynamo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := storepkg.StoredRecord{ID: rand.Text(), Kind: "snapshot", Repository: "test/options", Status: "ready", Created: time.Now().Unix(), PrintPages: []int{748, 340}, Prefix: "fixture", License: licensepkg.LicenseAssessment{Status: licensepkg.LicenseCandidate, ID: "Unlicense", ExactRootMatch: true, NoticesIncluded: true}}
	if err := store.Put(ctx, &snapshot); err != nil {
		t.Fatal(err)
	}
	var checkoutCalls atomic.Int32
	submissions := 0
	stripeStarted, stripeContended := make(chan struct{}), make(chan struct{})
	var charged int64
	const sku = "0850X1100BWSTDCW060UW444GXX"
	client := &http.Client{Transport: testutil.RoundTripper(func(r *http.Request) (*http.Response, error) {
		status, body := 200, `{"access_token":"token"}`
		switch r.URL.Path {
		case "/cover-dimensions/":
			status, body = 201, `{"width":"1490.000","height":"918.000","unit":"pt"}`
		case "/shipping-options/":
			body = `[{"level":"GROUND_HD","currency":"USD","cost_excl_tax":10.00,"carrier_service_name":"Ground"}]`
		case "/print-job-cost-calculations/":
			var p struct {
				Items []fulfillmentpkg.LuluQuoteItem `json:"line_items"`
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
		case "/v1/customers":
			body = `{"id":"cus_test_options"}`
		case "/v1/shipping_rates":
			body = `{"id":"shr_test_options"}`
		case "/v1/checkout/sessions":
			attempt := checkoutCalls.Add(1)
			if attempt > 1 {
				if attempt == 2 {
					close(stripeContended)
				}
				return &http.Response{StatusCode: 409, Body: io.NopCloser(strings.NewReader("{}"))}, nil
			}
			close(stripeStarted)
			select {
			case <-stripeContended:
			case <-time.After(5 * time.Second):
				return nil, errors.New("second checkout request did not reach Stripe")
			}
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
			var job fulfillmentpkg.LuluPrintJob
			if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
				t.Fatal(err)
			}
			if len(job.LineItems) != 2 || job.ShippingLevel != "GROUND_HD" {
				t.Fatal("wrong fulfillment selection")
			}
			for _, item := range job.LineItems {
				if item.Quantity != 2 || item.Printable.PackageID != sku || !strings.HasSuffix(item.Printable.Cover.URL, coverpkg.HardcoverCoverName+".pdf") {
					t.Fatalf("wrong fulfillment options: %+v", item)
				}
			}
			submissions++
			status, body = 201, `{"id":99999}`
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	c := &checkoutpkg.CheckoutConfig{Key: "rk_test_fixture", Origin: "http://localhost:8080", WebhookSecret: "whsec_options", TaxCode: "txcd_35010000", Amount: 2450, MarginCents: 500, ReserveBPS: 500, Client: client, Lulu: &fulfillmentpkg.LuluConfig{Client: client, PackageID: coverpkg.PaperbackPackage, S3Artifacts: true}}
	artifacts := quoteArtifacts{files: map[string][]byte{}}
	for i, pages := range snapshot.PrintPages {
		cover, err := coverpkg.RenderPaperbackCover(sourcepkg.RepositoryEdition{Repository: snapshot.Repository, Sha: "fixture"}, i+1, len(snapshot.PrintPages), pages)
		if err != nil {
			t.Fatal(err)
		}
		artifacts.files[storepkg.ArtifactKey(snapshot.Prefix, i+1, "cover")] = cover
	}
	jobs := &application{store: store, checkout: c, artifacts: artifacts, enforceLicense: true}
	handler := apiHandler(jobs)
	form := url.Values{"selection": {"all"}, "copies": {"2"}, "print_option": {"hardcover-gloss"}, "shipping_name": {"Sandbox Test"}, "shipping_phone": {"+12025550123"}, "shipping_line1": {"Test Street"}, "shipping_city": {"Atlanta"}, "shipping_state": {"GA"}, "shipping_zip": {"30309"}}
	post := func(path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest("POST", path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Origin", c.Origin)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	estimateForm := url.Values{"selection": {"all"}, "copies": {"2"}, "print_option": {"hardcover-gloss"}}
	estimateResponse := post("/v1/snapshots/"+snapshot.ID+"/book-estimate", estimateForm.Encode())
	if estimateResponse.Code != 200 {
		t.Fatalf("address-free estimate: %d %s", estimateResponse.Code, estimateResponse.Body.String())
	}
	var estimate apiv1.BookEstimate
	if err := protojson.Unmarshal(estimateResponse.Body.Bytes(), &estimate); err != nil || !estimate.Estimated || estimate.BooksCents <= 7000 {
		t.Fatalf("invalid book preview: %s", estimateResponse.Body.String())
	}
	response := post("/v1/snapshots/"+snapshot.ID+"/quote", form.Encode())
	if response.Code != 200 {
		t.Fatalf("quote: %d %s", response.Code, response.Body.String())
	}
	var quote apiv1.CheckoutQuote
	if err := protojson.Unmarshal(response.Body.Bytes(), &quote); err != nil {
		t.Fatal(err)
	}
	if quote.BooksCents+1000 <= 8500+2000 || quote.TotalCents != quote.BooksCents+1000+123 {
		t.Fatalf("underpriced or inconsistent quote: %+v", &quote)
	}
	orderID, _, ok := strings.Cut(quote.QuoteId, ".")
	if !ok || orderID == quote.QuoteId {
		t.Fatal("quote token must have its own secret")
	}
	readExpiry := func() types.AttributeValue {
		t.Helper()
		result, err := store.Client.GetItem(ctx, &dynamodb.GetItemInput{
			TableName: &store.Table, Key: storepkg.RecordKey("order", orderID), ConsistentRead: aws.Bool(true),
		})
		if err != nil {
			t.Fatal(err)
		}
		return result.Item["expires_at"]
	}
	unused, err := store.Get(ctx, "order", orderID)
	if err != nil {
		t.Fatal(err)
	}
	expires, ok := readExpiry().(*types.AttributeValueMemberN)
	if !ok || expires.Value != strconv.FormatInt(unused.QuoteExpires+86400, 10) {
		t.Fatalf("unused quote missing 24-hour retention: %v", expires)
	}
	if result := post("/repositories/"+snapshot.ID+"/checkout", url.Values{"quote_id": {orderID}}.Encode()); result.Code != 404 {
		t.Fatalf("order ID alone authorized checkout: %d", result.Code)
	}
	startCheckout := func() *httptest.ResponseRecorder {
		return post("/repositories/"+snapshot.ID+"/checkout", url.Values{"quote_id": {quote.QuoteId}, "amount": {"1"}, "copies": {"10"}, "print_option": {"standard-matte"}}.Encode())
	}
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- startCheckout() }()
	select {
	case <-stripeStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("first checkout request did not reach Stripe")
	}
	second := startCheckout()
	response = <-first
	for _, result := range []*httptest.ResponseRecorder{response, second, startCheckout()} {
		if result.Code != 303 || result.Header().Get("Location") != "https://checkout.stripe.com/c/pay/test" {
			t.Fatalf("checkout did not reuse saved session: %d %s", result.Code, result.Body.String())
		}
	}
	if checkoutCalls.Load() < 2 || charged != quote.BooksCents {
		t.Fatalf("quoted price changed or overlapping requests were not tested: calls=%d charged=%d", checkoutCalls.Load(), charged)
	}
	if readExpiry() != nil {
		t.Fatal("checkout did not remove the unused quote expiration")
	}
	body := fmt.Sprintf(`{"type":"checkout.session.completed","data":{"object":{"id":"cs_test_options","client_reference_id":%q,"payment_status":"paid","currency":"usd","amount_subtotal":%d,"amount_total":%d,"total_details":{"amount_tax":123,"amount_shipping":1000,"amount_discount":0},"shipping_cost":{"shipping_rate":"shr_test_options"},"customer_details":{"email":"sandbox@example.com","phone":"+12025550123"},"shipping_details":{"name":"Sandbox Test","address":{"line1":"Test Street","city":"Atlanta","state":"GA","postal_code":"30309","country":"US"}}}}}`, orderID, quote.BooksCents, quote.TotalCents)
	for range 2 {
		request := httptest.NewRequest("POST", "/v1/stripe/webhook", strings.NewReader(body))
		stamp := time.Now().Unix()
		mac := hmac.New(sha256.New, []byte(c.WebhookSecret))
		fmt.Fprintf(mac, "%d.%s", stamp, body)
		request.Header.Set("Stripe-Signature", fmt.Sprintf("t=%d,v1=%x", stamp, mac.Sum(nil)))
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, request)
		if res.Code != 204 {
			t.Fatalf("webhook: %d %s", res.Code, res.Body.String())
		}
		if err := jobs.fulfillment().FulfillNext(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if submissions != 1 {
		t.Fatalf("duplicate fulfillment: %d", submissions)
	}
	submitted, err := store.Get(ctx, "order", orderID)
	if err != nil {
		t.Fatal(err)
	}
	if err := jobs.fulfillment().SaveLuluJob(ctx, orderID, fulfillmentpkg.LuluJobStatus{ID: submitted.LuluID}, "SHIPPED", submitted.Version); err != nil {
		t.Fatal(err)
	}
	if err := jobs.fulfillment().SaveLuluJob(ctx, orderID, fulfillmentpkg.LuluJobStatus{ID: submitted.LuluID}, "CREATED", submitted.Version); !errors.Is(err, storepkg.ErrConflict) {
		t.Fatalf("stale status update returned %v", err)
	}
	after, err := store.Get(ctx, "order", orderID)
	if err != nil || after.VendorStatus != "SHIPPED" {
		t.Fatalf("stale update overwrote shipping status: %v, %v", after.VendorStatus, err)
	}
	if err := store.Update(ctx, "order", orderID, func(saved *storepkg.StoredRecord) error {
		saved.QuoteExpires = time.Now().Add(-time.Hour).Unix()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if result := post("/repositories/"+snapshot.ID+"/checkout", url.Values{"quote_id": {quote.QuoteId}}.Encode()); result.Code != 409 {
		t.Fatal("expired or paid quote reused")
	}
}
