package fulfillment

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"sourcebound/internal/testutil"
)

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
			c := LuluConfig{Client: &http.Client{Transport: testutil.RoundTripper(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "api.sandbox.lulu.com" {
					t.Fatal(r.URL)
				}
				if strings.HasSuffix(r.URL.Path, "/token") {
					return testutil.JSONResponse(200, `{"access_token":"secret"}`), nil
				}
				if len(steps) == 0 || r.Method != steps[0].method || r.URL.RequestURI() != steps[0].path {
					t.Fatal("unexpected request", r.Method, r.URL)
				}
				s := steps[0]
				steps = steps[1:]
				return testutil.JSONResponse(s.code, s.body), nil
			})}}
			err := c.EnsureSubscription(context.Background(), callback)
			if len(steps) != 0 || (err == nil) != (tc.wantErr == "") || (err != nil && (!strings.Contains(err.Error(), tc.wantErr) || strings.Contains(err.Error(), "secret"))) {
				t.Fatalf("error %v, steps remaining %d", err, len(steps))
			}
		})
	}
}
