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
	t.Setenv("SOURCEBOUND_LULU_ARTIFACT_ORIGIN", "")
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
					body = `{"id":"cs_test_lulu","url":"https://checkout.stripe.com/c/pay/cs_test_lulu"}`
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
			if code := sendEvent(handler, "paid", true); code != http.StatusNoContent || tokenCalls.Load() != 0 {
				t.Fatalf("paid webhook returned %d or contacted Lulu before the worker", code)
			}
			done := make(chan error, 1)
			go func() { done <- jobs.fulfillNext(t.Context()) }()
			select {
			case <-started:
			case err := <-done:
				t.Fatalf("fulfillment returned before submitting to Lulu: %v", err)
			case <-time.After(5 * time.Second):
				close(release)
				t.Fatal("timed out waiting for Lulu request")
			}

			// Use a second DB connection while the first outbound request is in flight.
			code := sendEvent(replayHandler, "paid", true)
			concurrentErr := reopened.fulfillNext(t.Context())
			close(release)
			if original := <-done; original != nil || concurrentErr != nil || code != http.StatusNoContent {
				t.Fatalf("fulfillment returned %v, concurrent worker %v, replay %d", original, concurrentErr, code)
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

func TestVolumeCheckoutSelection(t *testing.T) {
	t.Setenv("SOURCEBOUND_LULU_ARTIFACT_ORIGIN", "")
	const secret = "whsec_volume_test"
	jobs, err := openRepositoryJobs(filepath.Join(t.TempDir(), "volume-orders.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.db.Close()
	if _, err := jobs.db.Exec(`
		INSERT INTO repository_jobs (id, repository, status) VALUES ('edition', 'owner/repo', 'ready');
		INSERT INTO repository_volumes (repository_id, number, pages, pdf) VALUES
			('edition', 1, 800, x'31'), ('edition', 2, 800, x'32'), ('edition', 3, 400, x'33');
	`); err != nil {
		t.Fatal(err)
	}
	var stripeVolumes []string
	var luluVolumes []string
	var orderID string
	client := &http.Client{Transport: checkoutTestTransport(func(r *http.Request) (*http.Response, error) {
		code, body := http.StatusOK, ""
		switch r.URL.String() {
		case "https://api.stripe.com/v1/checkout/sessions":
			if err := r.ParseForm(); err != nil {
				return nil, err
			}
			orderID = r.Form.Get("client_reference_id")
			stripeVolumes = nil
			for i := 0; ; i++ {
				prefix := fmt.Sprintf("line_items[%d]", i)
				title := r.Form.Get(prefix + "[price_data][product_data][name]")
				if title == "" {
					break
				}
				if r.Form.Get(prefix+"[quantity]") != "1" || r.Form.Get(prefix+"[price_data][unit_amount]") != "2450" {
					t.Fatalf("unexpected Stripe line item %d: %v", i, r.Form)
				}
				stripeVolumes = append(stripeVolumes, title)
			}
			session := "cs_test_volumes_" + orderID
			body = fmt.Sprintf(`{"id":%q,"url":%q}`, session, "https://checkout.stripe.com/c/pay/"+session)
		case luluSandbox + "/auth/realms/glasstree/protocol/openid-connect/token":
			body = `{"access_token":"test-token"}`
		case luluSandbox + "/print-jobs/":
			var job luluPrintJob
			if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
				return nil, err
			}
			for _, item := range job.LineItems {
				luluVolumes = append(luluVolumes, item.ExternalID)
				if item.Quantity != 1 {
					t.Fatalf("unexpected volume quantity %d", item.Quantity)
				}
			}
			if len(job.LineItems) == 2 {
				third := job.LineItems[1]
				if third.Printable.Cover.URL != "https://example.test/cover-3.pdf" ||
					third.Printable.Interior != (luluPDF{URL: "https://example.test/volume-3.pdf", MD5: fmt.Sprintf("%x", md5.Sum([]byte("3")))}) {
					t.Fatalf("wrong PDFs for third volume: %+v", third)
				}
			}
			code, body = http.StatusCreated, `{"id":123}`
		default:
			return nil, fmt.Errorf("unexpected HTTP request to %s", r.URL)
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	t.Setenv("LULU_CLIENT_KEY", "sandbox-key")
	t.Setenv("LULU_CLIENT_SECRET", "sandbox-secret")
	t.Setenv("SOURCEBOUND_LULU_SNAPSHOT_ID", "edition")
	t.Setenv("SOURCEBOUND_LULU_POD_PACKAGE_ID", "test-package")
	t.Setenv("SOURCEBOUND_LULU_INTERIOR_URL", "")
	t.Setenv("SOURCEBOUND_LULU_COVER_URL", "")
	t.Setenv("SOURCEBOUND_LULU_VOLUME_FILES", `[
		{"interior_url":"https://example.test/volume-1.pdf","cover_url":"https://example.test/cover-1.pdf"},
		{"interior_url":"https://example.test/volume-2.pdf","cover_url":"https://example.test/cover-2.pdf"},
		{"interior_url":"https://example.test/volume-3.pdf","cover_url":"https://example.test/cover-3.pdf"}
	]`)
	lulu, err := loadLulu(client)
	if err != nil {
		t.Fatal(err)
	}
	jobs.checkout = &checkoutConfig{origin: "http://localhost:8080", amount: 2450, webhookSecret: secret, client: client, lulu: lulu}
	handler := apiHandler(jobs)
	page := httptest.NewRecorder()
	handler.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/repositories/edition", nil))
	for _, label := range []string{"Buy volume 1", "Buy all 3 volumes", "Buy selected volumes"} {
		if !strings.Contains(page.Body.String(), label) {
			t.Fatalf("missing checkout action %q", label)
		}
	}
	buy := func(form string) int {
		r := httptest.NewRequest(http.MethodPost, "/repositories/edition/checkout", strings.NewReader(form))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	for _, invalid := range []string{"selection=selected", "selection=selected&volume=4", "selection=selected&volume=1&volume=1"} {
		if code := buy(invalid); code != http.StatusBadRequest || orderID != "" {
			t.Fatalf("invalid selection created checkout: %s, status %d", invalid, code)
		}
	}
	for _, choice := range []struct {
		form, stored string
		numbers      []int
	}{
		{"selection=first", "[1]", []int{1}},
		{"selection=all", "[1,2,3]", []int{1, 2, 3}},
		{"selection=selected&volume=3&volume=1", "[1,3]", []int{1, 3}},
	} {
		if code := buy(choice.form); code != http.StatusSeeOther {
			t.Fatalf("checkout for %s returned %d", choice.form, code)
		}
		var saved string
		var amount int
		err := jobs.db.QueryRow(`SELECT volumes, amount_cents FROM print_orders WHERE id = ?`, orderID).Scan(&saved, &amount)
		if err != nil || saved != choice.stored || amount != 2450*len(choice.numbers) || len(stripeVolumes) != len(choice.numbers) {
			t.Fatalf("incorrect selection for %s: %q, %d, %v, %v", choice.form, saved, amount, stripeVolumes, err)
		}
		for i, number := range choice.numbers {
			if !strings.HasSuffix(stripeVolumes[i], fmt.Sprintf("Volume %d", number)) {
				t.Fatalf("wrong Stripe volumes: %v", stripeVolumes)
			}
		}
	}
	body := fmt.Sprintf(`{"type":"checkout.session.completed","data":{"object":{
		"id":%q,"client_reference_id":%q,"payment_status":"paid",
		"currency":"usd","amount_subtotal":4900,"amount_total":4900,"total_details":{},
		"customer_details":{"email":"test@example.com","phone":"+19195550100"},
		"shipping_details":{"name":"Test Recipient","address":{"line1":"123 Main St","city":"Raleigh",
		"state":"NC","country":"US","postal_code":"27601"}}
	}}}`, "cs_test_volumes_"+orderID, orderID)
	for range 2 {
		timestamp := time.Now().Unix()
		mac := hmac.New(sha256.New, []byte(secret))
		fmt.Fprintf(mac, "%d.%s", timestamp, body)
		r := httptest.NewRequest(http.MethodPost, "/v1/stripe/webhook", strings.NewReader(body))
		r.Header.Set("Stripe-Signature", fmt.Sprintf("t=%d,v1=%x", timestamp, mac.Sum(nil)))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusNoContent {
			t.Fatalf("webhook returned %d", w.Code)
		}
	}
	if len(luluVolumes) != 0 {
		t.Fatal("the webhook contacted Lulu before the worker ran")
	}
	for range 2 {
		if err := jobs.fulfillNext(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(luluVolumes, ",") != "edition-1,edition-3" {
		t.Fatalf("wrong Lulu submission or replayed order: %v", luluVolumes)
	}
}
