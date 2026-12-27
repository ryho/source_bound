package app

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sourcebound/internal/testutil"

	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	checkoutpkg "sourcebound/internal/checkout"
	fulfillmentpkg "sourcebound/internal/fulfillment"
	storepkg "sourcebound/internal/store"
)

func TestLuluWebhook(t *testing.T) {
	const secret = "test-lulu-secret"
	order := storepkg.StoredRecord{Kind: "order", ID: rand.Text(), OrderViewToken: rand.Text(), Version: 1, Paid: 1, LuluID: 42, LuluStatus: "submitted", VendorStatus: "CREATED"}
	reads, writes, lookups := 0, 0, 0
	// Exercise the SDK's real record encoding and conditional update without a server.
	db := &http.Client{Transport: testutil.RoundTripper(func(r *http.Request) (*http.Response, error) {
		switch r.Header.Get("X-Amz-Target") {
		case "DynamoDB_20120810.GetItem":
			reads++
			data, _ := json.Marshal(order)
			return testutil.JSONResponse(200, fmt.Sprintf(`{"Item":{"data":{"S":%q},"version":{"N":"%d"}}}`, data, order.Version)), nil
		case "DynamoDB_20120810.PutItem":
			var put struct {
				Item                map[string]struct{ S, N string }
				ConditionExpression string
			}
			if err := json.NewDecoder(r.Body).Decode(&put); err != nil || put.ConditionExpression != "version = :v" {
				t.Fatalf("unexpected write %v %v", put, err)
			}
			if err := json.Unmarshal([]byte(put.Item["data"].S), &order); err != nil {
				t.Fatal(err)
			}
			order.Version++
			writes++
			return testutil.JSONResponse(200, "{}"), nil
		}
		t.Fatalf("unexpected request %s", r.Header.Get("X-Amz-Target"))
		return nil, nil
	})}
	store := &storepkg.DynamoStore{Table: "orders", Client: dynamodb.New(dynamodb.Options{Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""), HTTPClient: db})}
	current := "IN_PRODUCTION"
	client := &http.Client{Transport: testutil.RoundTripper(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/token") {
			return testutil.JSONResponse(200, `{"access_token":"token"}`), nil
		}
		if r.Method != "GET" || r.URL.Path != "/print-jobs/42/" {
			t.Fatal(r.Method, r.URL.Path)
		}
		lookups++
		if current == "" {
			return testutil.JSONResponse(503, "{}"), nil
		}
		return testutil.JSONResponse(200, fmt.Sprintf(`{"id":42,"external_id":%q,"status":{"name":%q,"line_item_statuses":[
 {"name":"SHIPPED","messages":{"carrier_name":"Carrier","tracking_id":"ABC123","tracking_urls":["https://carrier.example/ABC123","javascript:alert(1)"]}},
 {"name":"SHIPPED","messages":{"tracking_id":"ABC123"}},
 {"name":"SHIPPED","messages":{"tracking_id":"XYZ789"}}
 ]},"costs":{"currency":"USD","total_cost_incl_tax":"8.50"}}`, order.ID, current)), nil
	})}
	jobs := &application{store: store, checkout: &checkoutpkg.CheckoutConfig{Lulu: &fulfillmentpkg.LuluConfig{Secret: secret, Client: client}}}
	handler := newLambdaHandler(jobs, apiHandler(jobs))
	send := func(id int, status string, encoded, tamper bool, want int) {
		t.Helper()
		body := fmt.Sprintf(`{"topic":"PRINT_JOB_STATUS_CHANGED", "data":{"id":%d,"external_id":%q,"status":{"name":%q},"title":"café"}}`, id, order.ID, status) + "\n"
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(body))
		sig := fmt.Sprintf("%x", mac.Sum(nil))
		if tamper {
			body = strings.TrimSpace(body)
		}
		if encoded {
			body = base64.StdEncoding.EncodeToString([]byte(body))
			sig = base64.StdEncoding.EncodeToString(mac.Sum(nil))
		}
		event := events.APIGatewayV2HTTPRequest{Version: "2.0", RawPath: fulfillmentpkg.LuluWebhookPath, Headers: map[string]string{"lulu-hmac-sha256": sig, "content-type": "application/json"}, Body: body, IsBase64Encoded: encoded, RequestContext: events.APIGatewayV2HTTPRequestContext{DomainName: "example.test", HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: "POST", Path: fulfillmentpkg.LuluWebhookPath}}}
		raw, _ := json.Marshal(event)
		out, err := handler(context.Background(), raw)
		if err != nil || out.(events.APIGatewayV2HTTPResponse).StatusCode != want {
			t.Fatalf("want %d, got %v %v", want, out, err)
		}
	}
	send(42, current, false, true, 401)
	if reads != 0 {
		t.Fatal("unauthenticated read")
	}
	send(43, current, false, false, 200)
	order.Paid = 0
	send(42, current, false, false, 200)
	order.Paid = 1
	order.LuluStatus = "needs_review"
	send(42, current, false, false, 200)
	order.LuluStatus = "submitting"
	send(42, current, false, false, 503)
	order.LuluStatus = "submitted"
	if lookups != 0 || writes != 0 {
		t.Fatal("unmatched or held order processed")
	}
	send(42, current, true, false, 200)
	send(42, current, false, false, 200)
	if lookups != 1 || writes != 1 || order.LuluPaidCents != 850 || order.VendorStatus != current {
		t.Fatal("duplicate delivery or missing cost", lookups, writes, order)
	}
	send(42, "CREATED", false, false, 200)
	if writes != 1 || order.VendorStatus != current {
		t.Fatal("stale event changed order")
	}
	if len(order.Shipments) != 0 {
		t.Fatal("tracking before shipment")
	}
	current = ""
	send(42, "SHIPPED", false, false, 503)
	current = "SHIPPED"
	send(42, current, false, false, 200)
	send(42, "IN_PRODUCTION", false, false, 200)
	if writes != 2 || order.VendorStatus != "SHIPPED" {
		t.Fatal("lost terminal state")
	}
	req := httptest.NewRequest("GET", "/v1/orders/"+order.ID, nil)
	req.Header.Set("Authorization", "Bearer "+order.OrderViewToken)
	response := httptest.NewRecorder()
	apiHandler(jobs).ServeHTTP(response, req)
	var view struct {
		Shipments []struct {
			Carrier, TrackingNumber string
			TrackingUrls            []string
		}
	}
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil || len(view.Shipments) != 2 {
		t.Fatalf("missing shipments: %s", response.Body.String())
	}
	first := view.Shipments[0]
	if first.Carrier != "Carrier" || first.TrackingNumber != "ABC123" || len(first.TrackingUrls) != 1 || first.TrackingUrls[0] != "https://carrier.example/ABC123" || view.Shipments[1].TrackingNumber != "XYZ789" {
		t.Fatalf("unexpected shipments: %+v", view.Shipments)
	}
}

func TestLuluWebhookSetup(t *testing.T) {
	const origin = "https://shop.example"
	var hooks []fulfillmentpkg.LuluSubscription
	writes := 0
	client := &http.Client{Transport: testutil.RoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.sandbox.lulu.com" {
			t.Fatal(r.URL)
		}
		if strings.HasSuffix(r.URL.Path, "/token") {
			return testutil.JSONResponse(200, `{"access_token":"token"}`), nil
		}
		if r.Header.Get("Authorization") != "Bearer token" {
			t.Fatal("missing bearer")
		}
		if r.Method == "GET" {
			if len(hooks) == 0 {
				return testutil.JSONResponse(200, `[]`), nil
			}
			data, _ := json.Marshal(hooks)
			return testutil.JSONResponse(200, string(data)), nil
		}
		code := 201
		if writes == 0 {
			if r.Method != "POST" || r.URL.Path != "/webhooks/" {
				t.Fatal(r.Method, r.URL)
			}
		} else {
			if r.Method != "PUT" || r.URL.Path != "/webhooks/123/" {
				t.Fatal(r.Method, r.URL)
			}
			code = 200
		}
		var h fulfillmentpkg.LuluSubscription
		if err := json.NewDecoder(r.Body).Decode(&h); err != nil || h.URL != origin+fulfillmentpkg.LuluWebhookPath || !h.Active || len(h.Topics) != 1 || h.Topics[0] != fulfillmentpkg.LuluStatusTopic {
			t.Fatal(h, err)
		}
		h.ID = json.RawMessage("123")
		hooks = []fulfillmentpkg.LuluSubscription{h}
		writes++
		data, _ := json.Marshal(h)
		return testutil.JSONResponse(code, string(data)), nil
	})}
	jobs := &application{adminPassword: "test-password", checkout: &checkoutpkg.CheckoutConfig{Origin: origin, Lulu: &fulfillmentpkg.LuluConfig{Client: client, Secret: "secret"}}}
	handler := apiHandler(jobs)
	submit := func(auth bool, token string, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", fulfillmentpkg.LuluSubscriptionPath, strings.NewReader(url.Values{"review_token": {token}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if auth {
			req.SetBasicAuth("admin", jobs.adminPassword)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatal(w.Code, w.Body)
		}
	}
	token := jobs.adminReviewToken(fulfillmentpkg.LuluSubscriptionPath)
	submit(false, token, 401)
	submit(true, "bad", 403)
	submit(true, token, 303)
	submit(true, token, 303)
	if writes != 1 {
		t.Fatal("duplicate subscription")
	}
	hooks[0].Active = false
	submit(true, token, 303)
	if writes != 2 || !hooks[0].Active {
		t.Fatal("did not reactivate")
	}
}

func TestAdminOrdersLuluStatus(t *testing.T) {
	const active = `[{"url":"https://shop.example/v1/lulu/webhook","is_active":true,"topics":["PRINT_JOB_STATUS_CHANGED"]}]`
	db := &http.Client{Transport: testutil.RoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("X-Amz-Target") != "DynamoDB_20120810.Query" {
			t.Fatal("unexpected database operation")
		}
		return testutil.JSONResponse(200, `{"Items":[]}`), nil
	})}
	store := &storepkg.DynamoStore{Table: "orders", Client: dynamodb.New(dynamodb.Options{Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""), HTTPClient: db})}
	for _, tc := range []struct{ status, body, action string }{
		{"Active", active, ""},
		{"Disabled", strings.Replace(active, "true", "false", 1), "Reactivate Lulu webhook"},
		{"Not registered", strings.Replace(active, "shop.example", "another.example", 1), "Enable Lulu webhook"},
		{"Missing print job updates", strings.Replace(active, fulfillmentpkg.LuluStatusTopic, "OTHER", 1), "Enable print job updates"},
		{"Status unavailable", "", ""},
	} {
		t.Run(tc.status, func(t *testing.T) {
			client := &http.Client{Transport: testutil.RoundTripper(func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, "/token") {
					return testutil.JSONResponse(200, `{"access_token":"token"}`), nil
				}
				if r.Method != "GET" || r.URL.Path != "/webhooks/" {
					t.Fatal("status check attempted to change subscription")
				}
				if tc.body == "" {
					return testutil.JSONResponse(503, "private detail"), nil
				}
				return testutil.JSONResponse(200, tc.body), nil
			})}
			jobs := &application{store: store, adminPassword: "test-password", checkout: &checkoutpkg.CheckoutConfig{Origin: "https://shop.example", Lulu: &fulfillmentpkg.LuluConfig{Client: client}}}
			req := httptest.NewRequest("GET", "/admin/orders?lulu=active", nil)
			req.SetBasicAuth("admin", jobs.adminPassword)
			w := httptest.NewRecorder()
			apiHandler(jobs).ServeHTTP(w, req)
			page := w.Body.String()
			if w.Code != 200 || !strings.Contains(page, ">"+tc.status+"</strong>") || !strings.Contains(page, "No paid orders yet.") || !strings.Contains(page, "Check again") || strings.Contains(page, "private detail") {
				t.Fatal(page)
			}
			if strings.Contains(page, fulfillmentpkg.LuluSubscriptionPath) != (tc.action != "") || !strings.Contains(page, tc.action) {
				t.Fatal(page)
			}
		})
	}
}
