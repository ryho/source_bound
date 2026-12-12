package main

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLuluSandboxCheckout(t *testing.T) {
	for _, response := range []struct {
		name   string
		code   int
		body   string
		status string
		jobID  sql.NullInt64
	}{
		{"accepted", http.StatusCreated, `{"id":735,"status":{"name":"CREATED"}}`, "submitted", sql.NullInt64{Int64: 735, Valid: true}},
		{"ambiguous failure", http.StatusBadGateway, `{}`, "needs_review", sql.NullInt64{}},
	} {
		t.Run(response.name, func(t *testing.T) {
			const secret = "whsec_test"
			const interior = "https://assets.example.test/snapshot.pdf"
			const cover = "https://assets.example.test/cover.pdf"
			const packageID = "0850X1100.BW.STD.PB.060UW444.MXX"
			const pdf = "saved repository PDF"
			var orderID string
			var submissions, tokenCalls atomic.Int32
			started := make(chan struct{})
			release := make(chan struct{})
			client := &http.Client{Transport: checkoutTestTransport(func(r *http.Request) (*http.Response, error) {
				code, body := http.StatusOK, ""
				switch r.URL.String() {
				case "https://api.stripe.com/v1/checkout/sessions":
					if err := r.ParseForm(); err != nil {
						return nil, err
					}
					orderID = r.Form.Get("client_reference_id")
					if r.Form.Get("phone_number_collection[enabled]") != "true" {
						t.Error("Stripe Checkout did not collect a shipping phone number")
					}
					body = `{"url":"https://checkout.stripe.com/c/pay/cs_test_lulu"}`
				case luluSandbox + "/auth/realms/glasstree/protocol/openid-connect/token":
					tokenCalls.Add(1)
					key, secret, ok := r.BasicAuth()
					if err := r.ParseForm(); err != nil {
						return nil, err
					}
					if !ok || key != "sandbox-key" || secret != "sandbox-secret" || r.Form.Get("grant_type") != "client_credentials" {
						t.Error("invalid Lulu token request")
					}
					body = `{"access_token":"sandbox-token"}`
				case luluSandbox + "/print-jobs/":
					if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer sandbox-token" {
						t.Error("invalid Lulu print job request")
					}
					var job luluPrintJob
					if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
						t.Error(err)
					}
					wantAddress := luluAddress{
						Name: "Test Recipient", Street1: "123 Main St", Street2: "Unit 2", City: "Raleigh",
						State: "NC", Country: "US", Postcode: "27601", Phone: "+19195550100", Email: "test@example.com",
					}
					if job.ExternalID != orderID || job.ShippingLevel != "MAIL" || job.ContactEmail != wantAddress.Email ||
						job.ShippingAddress != wantAddress || len(job.LineItems) != 1 {
						t.Errorf("unexpected Lulu print job: %+v", job)
					} else {
						item := job.LineItems[0]
						if item.ExternalID != "snapshot" || item.Title != "owner/repo" || item.Quantity != 1 ||
							item.Printable.PackageID != packageID || item.Printable.Cover.URL != cover ||
							item.Printable.Interior != (luluPDF{URL: interior, MD5: fmt.Sprintf("%x", md5.Sum([]byte(pdf)))}) {
							t.Errorf("unexpected Lulu line item: %+v", item)
						}
					}
					if submissions.Add(1) == 1 {
						close(started)
						<-release
					}
					code, body = response.code, response.body
				default:
					return nil, fmt.Errorf("unexpected HTTP request to %s", r.URL)
				}
				return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			for name, value := range map[string]string{
				"STRIPE_SECRET_KEY":               "sk_test_mock",
				"STRIPE_WEBHOOK_SECRET":           secret,
				"SOURCEBOUND_PUBLIC_URL":          "http://localhost:8080",
				"SOURCEBOUND_PRINT_PRICE_CENTS":   "2450",
				"SOURCEBOUND_PRINT_TAX_CODE":      "",
				"LULU_CLIENT_KEY":                 "sandbox-key",
				"LULU_CLIENT_SECRET":              "sandbox-secret",
				"SOURCEBOUND_LULU_SNAPSHOT_ID":    "snapshot",
				"SOURCEBOUND_LULU_INTERIOR_URL":   interior,
				"SOURCEBOUND_LULU_COVER_URL":      cover,
				"SOURCEBOUND_LULU_POD_PACKAGE_ID": packageID,
			} {
				t.Setenv(name, value)
			}
			checkout, err := loadCheckout()
			if err != nil || checkout == nil || checkout.lulu == nil {
				t.Fatalf("could not load sandbox checkout config: %v", err)
			}
			checkout.client.Transport = client.Transport

			path := filepath.Join(t.TempDir(), "orders.db")
			open := func() *repositoryJobs {
				t.Helper()
				jobs, err := openRepositoryJobs(path)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { jobs.db.Close() })
				jobs.checkout = checkout
				return jobs
			}
			jobs := open()
			if _, err := jobs.db.Exec(`INSERT INTO repository_jobs (id, repository, status, pdf)
				VALUES ('snapshot', 'owner/repo', 'ready', ?), ('other', 'owner/repo', 'ready', ?)`, []byte(pdf), []byte("other PDF")); err != nil {
				t.Fatal(err)
			}
			handler := apiHandler(jobs)
			for id, want := range map[string]int{"other": http.StatusConflict, "snapshot": http.StatusSeeOther} {
				recorder := httptest.NewRecorder()
				handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/repositories/"+id+"/checkout", nil))
				if recorder.Code != want {
					t.Fatalf("checkout for %s returned %d, want %d", id, recorder.Code, want)
				}
			}
			sendEvent := func(h http.Handler, paymentStatus string, signed bool) int {
				body := fmt.Sprintf(`{"type":"checkout.session.completed","data":{"object":{
					"id":"cs_test_lulu","client_reference_id":%q,"payment_status":%q,
					"currency":"usd","amount_subtotal":2450,"amount_total":2450,
					"total_details":{"amount_tax":0,"amount_shipping":0,"amount_discount":0},
					"customer_details":{"email":"test@example.com","phone":"+19195550100"},
					"collected_information":{"shipping_details":{"name":"Test Recipient",
					"address":{"line1":"123 Main St","line2":"Unit 2","city":"Raleigh","state":"NC","country":"US","postal_code":"27601"}}}
				}}}`, orderID, paymentStatus)
				req := httptest.NewRequest(http.MethodPost, "/v1/stripe/webhook", strings.NewReader(body))
				if signed {
					timestamp := time.Now().Unix()
					mac := hmac.New(sha256.New, []byte(secret))
					fmt.Fprintf(mac, "%d.%s", timestamp, body)
					req.Header.Set("Stripe-Signature", fmt.Sprintf("t=%d,v1=%x", timestamp, mac.Sum(nil)))
				}
				recorder := httptest.NewRecorder()
				h.ServeHTTP(recorder, req)
				return recorder.Code
			}

			if code := sendEvent(handler, "unpaid", true); code != http.StatusNoContent || tokenCalls.Load() != 0 {
				t.Fatalf("unpaid webhook returned %d or contacted Lulu", code)
			}
			if code := sendEvent(handler, "paid", false); code != http.StatusBadRequest || tokenCalls.Load() != 0 {
				t.Fatalf("unsigned webhook returned %d or contacted Lulu", code)
			}
			reopened := open()
			replayHandler := apiHandler(reopened)
			done := make(chan int, 1)
			go func() { done <- sendEvent(handler, "paid", true) }()
			select {
			case <-started:
			case code := <-done:
				t.Fatalf("first paid webhook returned %d before submitting to Lulu", code)
			case <-time.After(5 * time.Second):
				close(release)
				t.Fatal("timed out waiting for Lulu request")
			}

			// Use a second DB connection while the first outbound request is in flight.
			code := sendEvent(replayHandler, "paid", true)
			close(release)
			if original := <-done; original != http.StatusNoContent || code != http.StatusNoContent {
				t.Fatalf("paid webhook returned %d, concurrent replay returned %d", original, code)
			}
			if err := jobs.db.Close(); err != nil {
				t.Fatal(err)
			}
			if code := sendEvent(replayHandler, "paid", true); code != http.StatusNoContent {
				t.Fatalf("webhook replay after closing original DB returned %d", code)
			}
			if submissions.Load() != 1 || tokenCalls.Load() != 1 {
				t.Fatalf("saw %d Lulu submissions and %d token requests, want one each", submissions.Load(), tokenCalls.Load())
			}
			var status string
			var jobID sql.NullInt64
			if err := reopened.db.QueryRow(`SELECT lulu_status, lulu_job_id FROM print_orders
				WHERE id = ? AND repository_id = 'snapshot' AND paid_at IS NOT NULL`, orderID).Scan(&status, &jobID); err != nil {
				t.Fatal(err)
			}
			if status != response.status || jobID != response.jobID {
				t.Fatalf("stored Lulu status %q and ID %+v, want %q and %+v", status, jobID, response.status, response.jobID)
			}
		})
	}
}
