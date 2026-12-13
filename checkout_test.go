package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type checkoutTestTransport func(*http.Request) (*http.Response, error)

func (f checkoutTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestPrintCheckout(t *testing.T) {
	jobs, err := openRepositoryJobs(filepath.Join(t.TempDir(), "checkout.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.db.Close()
	if _, err := jobs.db.Exec(`INSERT INTO repository_jobs (id, repository, status) VALUES ('snapshot', 'owner/repo', 'ready'), ('pending', 'owner/repo', 'queued')`); err != nil {
		t.Fatal(err)
	}
	const checkoutURL = "https://checkout.stripe.com/c/pay/cs_test_example"
	const secret = "whsec_example"
	sessionID := "cs_test_example"
	var orderID string
	jobs.checkout = &checkoutConfig{
		origin: "http://localhost:8080", amount: 2450, taxCode: "txcd_35010000", webhookSecret: secret,
		client: &http.Client{Transport: checkoutTestTransport(func(r *http.Request) (*http.Response, error) {
			if err := r.ParseForm(); err != nil {
				return nil, err
			}
			orderID = r.Form.Get("client_reference_id")
			if orderID == "" || r.Header.Get("Idempotency-Key") != orderID ||
				r.Form.Get("line_items[0][price_data][unit_amount]") != "2450" ||
				r.Form.Get("automatic_tax[enabled]") != "true" ||
				r.Form.Get("line_items[0][price_data][tax_behavior]") != "exclusive" ||
				r.Form.Get("line_items[0][price_data][product_data][tax_code]") != "txcd_35010000" ||
				r.Form.Get("shipping_address_collection[allowed_countries][0]") != "US" ||
				r.Form.Get("success_url") != "http://localhost:8080"+orderPath(orderID) {
				t.Fatalf("unexpected Stripe form: %v", r.Form)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
				fmt.Sprintf(`{"id":"cs_test_example","url":%q}`, checkoutURL)))}, nil
		})},
	}
	handler := apiHandler(jobs)
	pending := httptest.NewRecorder()
	handler.ServeHTTP(pending, httptest.NewRequest(http.MethodPost, "/repositories/pending/checkout", nil))
	if pending.Code != http.StatusConflict {
		t.Fatalf("pending checkout returned %d", pending.Code)
	}
	page := httptest.NewRecorder()
	handler.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/repositories/snapshot", nil))
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Test print checkout · $24.50") {
		t.Fatalf("checkout form missing from ready page: %d", page.Code)
	}
	start := httptest.NewRecorder()
	handler.ServeHTTP(start, httptest.NewRequest(http.MethodPost, "/repositories/snapshot/checkout", nil))
	if start.Code != http.StatusSeeOther || start.Header().Get("Location") != checkoutURL {
		t.Fatalf("unexpected checkout redirect: %d %s", start.Code, start.Header().Get("Location"))
	}

	sendEvent := func(subtotal, tax, total int, valid bool) int {
		body := fmt.Sprintf(`{"type":"checkout.session.completed","data":{"object":{"id":%q,"client_reference_id":%q,"payment_status":"paid","currency":"usd","amount_subtotal":%d,"amount_total":%d,"total_details":{"amount_tax":%d,"amount_shipping":0,"amount_discount":0}}}}`, sessionID, orderID, subtotal, total, tax)
		request := httptest.NewRequest(http.MethodPost, "/v1/stripe/webhook", strings.NewReader(body))
		if valid {
			timestamp := time.Now().Unix()
			mac := hmac.New(sha256.New, []byte(secret))
			fmt.Fprintf(mac, "%d.%s", timestamp, body)
			request.Header.Set("Stripe-Signature", fmt.Sprintf("t=%d,v1=%x", timestamp, mac.Sum(nil)))
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response.Code
	}
	paidAt := func() sql.NullInt64 {
		t.Helper()
		var paid sql.NullInt64
		if err := jobs.db.QueryRow(`SELECT paid_at FROM print_orders WHERE id = ? AND repository_id = 'snapshot'`, orderID).Scan(&paid); err != nil {
			t.Fatal(err)
		}
		return paid
	}
	if status := sendEvent(2450, 196, 2646, false); status != http.StatusBadRequest || paidAt().Valid {
		t.Fatal("accepted an unsigned event")
	}
	if status := sendEvent(2400, 196, 2596, true); status != http.StatusNoContent || paidAt().Valid {
		t.Fatal("accepted a mismatched amount")
	}
	if status := sendEvent(2450, 196, 2450, true); status != http.StatusBadRequest || paidAt().Valid {
		t.Fatal("accepted an inconsistent total")
	}
	if status := sendEvent(2450, 196, 2646, true); status != http.StatusNoContent {
		t.Fatalf("paid event returned %d", status)
	}
	var tax, total int
	if err := jobs.db.QueryRow(`SELECT tax_cents, total_cents FROM print_orders WHERE id = ?`, orderID).Scan(&tax, &total); err != nil || tax != 196 || total != 2646 {
		t.Fatalf("wrong recorded totals: tax=%d total=%d err=%v", tax, total, err)
	}
	paid := paidAt()
	if !paid.Valid {
		t.Fatal("confirmed payment was not recorded")
	}
	if status := sendEvent(2450, 196, 2646, true); status != http.StatusNoContent || paidAt() != paid {
		t.Fatal("webhook retry changed payment state")
	}
	orderID, sessionID = "untaxed-order", "cs_test_untaxed"
	if _, err := jobs.db.Exec(`INSERT INTO print_orders (id, repository_id, amount_cents) VALUES (?, 'snapshot', 2450)`, orderID); err != nil {
		t.Fatal(err)
	}
	if status := sendEvent(2450, 0, 2450, true); status != http.StatusNoContent || !paidAt().Valid {
		t.Fatalf("untaxed payment was not recorded: %d", status)
	}
	if err := jobs.db.QueryRow(`SELECT tax_cents, total_cents FROM print_orders WHERE id = ?`, orderID).Scan(&tax, &total); err != nil || tax != 0 || total != 2450 {
		t.Fatalf("wrong recorded untaxed totals: tax=%d total=%d err=%v", tax, total, err)
	}
}
