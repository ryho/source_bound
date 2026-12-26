package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

func webhookResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestLuluWebhook(t *testing.T) {
	const secret = "test-lulu-secret"
	order := storedRecord{Kind: "order", ID: rand.Text(), Version: 1, Paid: 1, LuluID: 42, LuluStatus: "submitted", VendorStatus: "CREATED"}
	reads, writes, lookups := 0, 0, 0
	// Exercise the SDK's real record encoding and conditional update without a server.
	db := &http.Client{Transport: dynamoCheckoutTransport(func(r *http.Request) (*http.Response, error) {
		switch r.Header.Get("X-Amz-Target") {
		case "DynamoDB_20120810.GetItem":
			reads++
			data, _ := json.Marshal(order)
			return webhookResponse(200, fmt.Sprintf(`{"Item":{"data":{"S":%q},"version":{"N":"%d"}}}`, data, order.Version)), nil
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
			return webhookResponse(200, "{}"), nil
		}
		t.Fatalf("unexpected request %s", r.Header.Get("X-Amz-Target"))
		return nil, nil
	})}
	store := &dynamoStore{table: "orders", client: dynamodb.New(dynamodb.Options{Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""), HTTPClient: db})}
	current := "IN_PRODUCTION"
	client := &http.Client{Transport: dynamoCheckoutTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/token") {
			return webhookResponse(200, `{"access_token":"token"}`), nil
		}
		if r.Method != "GET" || r.URL.Path != "/print-jobs/42/" {
			t.Fatal(r.Method, r.URL.Path)
		}
		lookups++
		if current == "" {
			return webhookResponse(503, "{}"), nil
		}
		return webhookResponse(200, fmt.Sprintf(`{"id":42,"external_id":%q,"status":{"name":%q},"costs":{"currency":"USD","total_cost_incl_tax":"8.50"}}`, order.ID, current)), nil
	})}
	jobs := &repositoryJobs{store: store, checkout: &checkoutConfig{lulu: &luluConfig{secret: secret, client: client}}}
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
		event := events.APIGatewayV2HTTPRequest{Version: "2.0", RawPath: luluWebhookPath, Headers: map[string]string{"lulu-hmac-sha256": sig, "content-type": "application/json"}, Body: body, IsBase64Encoded: encoded, RequestContext: events.APIGatewayV2HTTPRequestContext{DomainName: "example.test", HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: "POST", Path: luluWebhookPath}}}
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
	current = ""
	send(42, "SHIPPED", false, false, 503)
	current = "SHIPPED"
	send(42, current, false, false, 200)
	send(42, "IN_PRODUCTION", false, false, 200)
	if writes != 2 || order.VendorStatus != "SHIPPED" {
		t.Fatal("lost terminal state")
	}
}

func TestLuluWebhookSetup(t *testing.T) {
	const origin = "https://shop.example"
	var hooks []luluSubscription
	writes := 0
	client := &http.Client{Transport: dynamoCheckoutTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.sandbox.lulu.com" {
			t.Fatal(r.URL)
		}
		if strings.HasSuffix(r.URL.Path, "/token") {
			return webhookResponse(200, `{"access_token":"token"}`), nil
		}
		if r.Header.Get("Authorization") != "Bearer token" {
			t.Fatal("missing bearer")
		}
		if r.Method == "GET" {
			if len(hooks) == 0 {
				return webhookResponse(200, `[]`), nil
			}
			data, _ := json.Marshal(hooks)
			return webhookResponse(200, string(data)), nil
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
		var h luluSubscription
		if err := json.NewDecoder(r.Body).Decode(&h); err != nil || h.URL != origin+luluWebhookPath || !h.Active || len(h.Topics) != 1 || h.Topics[0] != luluStatusTopic {
			t.Fatal(h, err)
		}
		h.ID = json.RawMessage("123")
		hooks = []luluSubscription{h}
		writes++
		data, _ := json.Marshal(h)
		return webhookResponse(code, string(data)), nil
	})}
	jobs := &repositoryJobs{adminPassword: "test-password", checkout: &checkoutConfig{origin: origin, lulu: &luluConfig{client: client, secret: "secret"}}}
	handler := apiHandler(jobs)
	submit := func(auth bool, token string, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", luluSubscriptionPath, strings.NewReader(url.Values{"review_token": {token}}.Encode()))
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
	token := jobs.adminReviewToken(luluSubscriptionPath)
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

func TestLuluSubscriptionResponses(t *testing.T) {
	const callback = "https://shop.example/v1/lulu/webhook"
	const active = `{"id":"hook-1","url":"https://shop.example/v1/lulu/webhook","topics":["PRINT_JOB_STATUS_CHANGED"],"is_active":true}`
	type response struct {
		method, path string
		code         int
		body         string
	}
	empty := response{"GET", "/webhooks/", 200, "[]"}
	found := response{"GET", "/webhooks/", 200, "[" + active + "]"}
	for _, tc := range []struct {
		name    string
		steps   []response
		wantErr string
	}{
		{"pagination", []response{
			{"GET", "/webhooks/", 200, `{"results":[],"next":"https://other.example/?page=2"}`},
			{"GET", "/webhooks/?page=2", 200, `{"next":null,"results":[` + active + `]}`},
		}, ""},
		{"empty write response", []response{empty, {"POST", "/webhooks/", 204, ""}, found}, ""},
		{"reactivate string id", []response{
			{"GET", "/webhooks/", 200, "[" + strings.Replace(active, "true", "false", 1) + "]"},
			{"PUT", "/webhooks/hook-1/", 200, active},
		}, ""},
		{"unexpected list", []response{{"GET", "/webhooks/", 200, `{"error":"secret"}`}}, "Unexpected response format while listing subscriptions"},
		{"blocked create", []response{empty, {"POST", "/webhooks/", 403, "secret"}}, "HTTP 403 while creating"},
		{"not confirmed", []response{empty, {"POST", "/webhooks/", 201, "{}"}, empty}, "did not list an active subscription"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := tc.steps
			c := luluConfig{client: &http.Client{Transport: dynamoCheckoutTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "api.sandbox.lulu.com" {
					t.Fatal(r.URL)
				}
				if strings.HasSuffix(r.URL.Path, "/token") {
					return webhookResponse(200, `{"access_token":"secret"}`), nil
				}
				if len(steps) == 0 || r.Method != steps[0].method || r.URL.RequestURI() != steps[0].path {
					t.Fatal("unexpected request", r.Method, r.URL)
				}
				s := steps[0]
				steps = steps[1:]
				return webhookResponse(s.code, s.body), nil
			})}}
			err := c.ensureSubscription(context.Background(), callback)
			if len(steps) != 0 || (err == nil) != (tc.wantErr == "") || (err != nil && (!strings.Contains(err.Error(), tc.wantErr) || strings.Contains(err.Error(), "secret"))) {
				t.Fatalf("error %v, steps remaining %d", err, len(steps))
			}
		})
	}
}

func TestAdminOrdersLuluStatus(t *testing.T) {
	const active = `[{"url":"https://shop.example/v1/lulu/webhook","is_active":true,"topics":["PRINT_JOB_STATUS_CHANGED"]}]`
	db := &http.Client{Transport: dynamoCheckoutTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("X-Amz-Target") != "DynamoDB_20120810.Query" {
			t.Fatal("unexpected database operation")
		}
		return webhookResponse(200, `{"Items":[]}`), nil
	})}
	store := &dynamoStore{table: "orders", client: dynamodb.New(dynamodb.Options{Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""), HTTPClient: db})}
	for _, tc := range []struct{ status, body, action string }{
		{"Active", active, ""},
		{"Disabled", strings.Replace(active, "true", "false", 1), "Reactivate Lulu webhook"},
		{"Not registered", strings.Replace(active, "shop.example", "another.example", 1), "Enable Lulu webhook"},
		{"Missing print job updates", strings.Replace(active, luluStatusTopic, "OTHER", 1), "Enable print job updates"},
		{"Status unavailable", "", ""},
	} {
		t.Run(tc.status, func(t *testing.T) {
			client := &http.Client{Transport: dynamoCheckoutTransport(func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, "/token") {
					return webhookResponse(200, `{"access_token":"token"}`), nil
				}
				if r.Method != "GET" || r.URL.Path != "/webhooks/" {
					t.Fatal("status check attempted to change subscription")
				}
				if tc.body == "" {
					return webhookResponse(503, "private detail"), nil
				}
				return webhookResponse(200, tc.body), nil
			})}
			jobs := &repositoryJobs{store: store, adminPassword: "test-password", checkout: &checkoutConfig{origin: "https://shop.example", lulu: &luluConfig{client: client}}}
			req := httptest.NewRequest("GET", "/admin/orders?lulu=active", nil)
			req.SetBasicAuth("admin", jobs.adminPassword)
			w := httptest.NewRecorder()
			apiHandler(jobs).ServeHTTP(w, req)
			page := w.Body.String()
			if w.Code != 200 || !strings.Contains(page, ">"+tc.status+"</strong>") || !strings.Contains(page, "No paid orders yet.") || !strings.Contains(page, "Check again") || strings.Contains(page, "private detail") {
				t.Fatal(page)
			}
			if strings.Contains(page, luluSubscriptionPath) != (tc.action != "") || !strings.Contains(page, tc.action) {
				t.Fatal(page)
			}
		})
	}
}
