package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestQuotedOrderReviewAndReconciliation(t *testing.T) {
	jobs, err := openRepositoryJobs(filepath.Join(t.TempDir(), "orders.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.db.Close()
	_, err = jobs.db.Exec(`
		INSERT INTO repository_jobs (id, repository, status) VALUES ('quote-edition', 'owner/repo', 'ready');
		INSERT INTO repository_volumes (repository_id, number, pages, pdf) VALUES
			('quote-edition', 1, 800, x'31'), ('quote-edition', 2, 401, x'32');
		INSERT INTO repository_print_files (repository_id, number, pages, package_id, interior, cover) VALUES
			('quote-edition', 1, 800, ?, x'31', x'31'), ('quote-edition', 2, 404, ?, x'32', x'32');
	`, paperbackPackage, paperbackPackage)
	if err != nil {
		t.Fatal(err)
	}
	var orderID string
	client := &http.Client{Transport: checkoutTestTransport(func(r *http.Request) (*http.Response, error) {
		code, body := http.StatusOK, ""
		switch {
		case r.URL.Path == "/auth/realms/glasstree/protocol/openid-connect/token":
			body = `{"access_token":"mock"}`
		case r.URL.Path == "/print-job-cost-calculations/":
			var request struct {
				Items    []luluQuoteItem `json:"line_items"`
				Address  luluAddress     `json:"shipping_address"`
				Shipping string          `json:"shipping_option"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				return nil, err
			}
			if len(request.Items) != 1 || request.Items[0] != (luluQuoteItem{PackageID: paperbackPackage, Pages: 404, Quantity: 1}) ||
				request.Address.State != "GA" || request.Shipping != luluShippingLevel {
				t.Fatalf("unexpected Lulu quote request: %+v", request)
			}
			code, body = http.StatusCreated, `{"currency":"USD","shipping_cost":{"total_cost_excl_tax":"5.69"},"total_cost_incl_tax":"22.18"}`
		case r.URL.Host == "api.stripe.com":
			if err := r.ParseForm(); err != nil {
				return nil, err
			}
			orderID = r.Form.Get("client_reference_id")
			if r.Form.Get("shipping_options[0][shipping_rate_data][fixed_amount][amount]") != "569" ||
				r.Form.Get("shipping_options[0][shipping_rate_data][tax_code]") != "txcd_92010001" ||
				r.Form.Get("success_url") != "https://print.example.test"+orderPath(orderID) {
				t.Fatalf("wrong Stripe quote: %s", r.Form)
			}
			body = `{"id":"cs_test_quote","url":"https://checkout.stripe.com/c/pay/cs_test_quote"}`
		case r.URL.Path == "/print-jobs/" && r.Method == http.MethodGet:
			if r.URL.Query().Get("search") != orderID {
				t.Fatal("Lulu reconciliation did not search by the order reference")
			}
			body = fmt.Sprintf(`{"next":null,"results":[{"id":123,"external_id":%q,"status":{"name":"IN_PRODUCTION"}}]}`, orderID)
		default:
			t.Fatalf("unexpected outbound request: %s %s", r.Method, r.URL.Path)
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	jobs.checkout = &checkoutConfig{
		origin: "https://print.example.test", amount: 2450, taxCode: "txcd_35010000", client: client,
		lulu: &luluConfig{artifactOrigin: "https://print.example.test", packageID: paperbackPackage, client: client},
	}
	jobs.adminPassword = "a-test-password-long-enough"
	handler := apiHandler(jobs)
	form := url.Values{
		"selection": {"selected"}, "volume": {"2"},
		"shipping_name": {"Test Recipient"}, "shipping_phone": {"+14045550123"},
		"shipping_line1": {"123 Main St"}, "shipping_city": {"Atlanta"}, "shipping_state": {"GA"}, "shipping_zip": {"30303"},
	}
	r := httptest.NewRequest(http.MethodPost, "/repositories/quote-edition/checkout", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther || orderID == "" {
		t.Fatalf("quoted checkout returned %d: %s", w.Code, w.Body.String())
	}
	var shipping, vendor int
	if err := jobs.db.QueryRow(`SELECT shipping_cents, quote_cost_cents FROM print_orders WHERE id = ?`, orderID).Scan(&shipping, &vendor); err != nil || shipping != 569 || vendor != 2218 {
		t.Fatalf("wrong stored quote: %d, %d, %v", shipping, vendor, err)
	}
	address := luluAddress{Name: "Test Recipient", Phone: "+14045550123", Email: "test@example.com",
		Street1: "999 Different St", City: "Atlanta", State: "GA", Country: "US", Postcode: "30303"}
	if err := jobs.recordPayment(t.Context(), orderID, "cs_test_quote", 2450, 569, 200, 3219, address); err != nil {
		t.Fatal(err)
	}
	var status string
	var count int
	if err := jobs.db.QueryRow(`SELECT lulu_status, (SELECT count(*) FROM fulfillment_queue) FROM print_orders WHERE id = ?`, orderID).Scan(&status, &count); err != nil || status != "needs_review" || count != 0 {
		t.Fatalf("changed destination was queued: %s, %d, %v", status, count, err)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, orderPath(orderID), nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "fulfillment needs review") || strings.Contains(w.Body.String(), address.Email) {
		t.Fatalf("unexpected customer order page: %d", w.Code)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/orders", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("admin route returned %d without credentials", w.Code)
	}
	r = httptest.NewRequest(http.MethodPost, "/admin/orders/"+orderID+"/reconcile", nil)
	r.SetBasicAuth("admin", jobs.adminPassword)
	r.Header.Set("Origin", jobs.checkout.origin)
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("reconciliation returned %d: %s", w.Code, w.Body.String())
	}
	order, err := scanOrderView(jobs.db.QueryRow(orderViewSelect+" WHERE o.id = ?", orderID))
	if err != nil || order.LuluJob != 123 || order.VendorStatus != "IN_PRODUCTION" {
		t.Fatalf("job was not reconciled: %+v, %v", order, err)
	}
}

func TestExpiredFulfillmentClaimIsHeldForReview(t *testing.T) {
	jobs, err := openRepositoryJobs(filepath.Join(t.TempDir(), "restart.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.db.Close()
	jobs.checkout = &checkoutConfig{lulu: &luluConfig{}}
	if _, err := jobs.db.Exec(`
		INSERT INTO repository_jobs (id, repository, status) VALUES ('snapshot', 'owner/repo', 'ready');
		INSERT INTO print_orders (id, repository_id, amount_cents, lulu_status, paid_at) VALUES
			('interrupted', 'snapshot', 2450, 'submitting', unixepoch()),
			('waiting', 'snapshot', 2450, 'awaiting_payment', unixepoch());
		INSERT INTO fulfillment_queue (order_id, address, claim_until) VALUES ('interrupted', '{}', 1), ('waiting', '{}', NULL);
	`); err != nil {
		t.Fatal(err)
	}
	claim, err := jobs.claimFulfillment(t.Context())
	if err != nil || claim.orderID != "waiting" {
		t.Fatalf("worker did not resume the waiting order: %+v %v", claim, err)
	}
	var status string
	if err := jobs.db.QueryRow(`SELECT lulu_status FROM print_orders WHERE id = 'interrupted'`).Scan(&status); err != nil || status != "needs_review" {
		t.Fatalf("interrupted order was not held for review: %q %v", status, err)
	}
}
