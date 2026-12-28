package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	storepkg "sourcebound/internal/store"
	"sourcebound/internal/testutil"
)

func TestApprovalEmail(t *testing.T) {
	t.Setenv("SOURCEBOUND_PUBLIC_URL", "https://usesourcebound.com")
	t.Setenv("SOURCEBOUND_ORDER_EMAIL_FROM", "orders@usesourcebound.com")
	record := storepkg.StoredRecord{ID: "book", Kind: "snapshot", Status: "ready", Version: 1, Repository: "owner/project", PrintPages: []int{80}}
	record.Options.BookTitle = "A & B"
	db := &http.Client{Transport: testutil.RoundTripper(func(r *http.Request) (*http.Response, error) {
		switch r.Header.Get("X-Amz-Target") {
		case "DynamoDB_20120810.TransactWriteItems":
			return testutil.JSONResponse(200, "{}"), nil
		case "DynamoDB_20120810.GetItem":
			data, _ := json.Marshal(record)
			return testutil.JSONResponse(200, fmt.Sprintf(`{"Item":{"data":{"S":%q},"version":{"N":"%d"}}}`, data, record.Version)), nil
		case "DynamoDB_20120810.PutItem":
			var put struct{ Item map[string]struct{ S string } }
			if err := json.NewDecoder(r.Body).Decode(&put); err != nil {
				t.Fatal(err)
			}
			record = storepkg.StoredRecord{}
			if err := json.Unmarshal([]byte(put.Item["data"].S), &record); err != nil {
				t.Fatal(err)
			}
			record.Version++
			if put.Item["mail"].S != record.PendingEmail() {
				t.Fatal("incorrect mail index")
			}
			return testutil.JSONResponse(200, "{}"), nil
		}
		t.Fatal("unexpected database request")
		return nil, nil
	})}
	jobs := &application{enforceLicense: true, store: &storepkg.DynamoStore{Table: "test", Client: dynamodb.New(dynamodb.Options{Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""), HTTPClient: db})}}
	handler := apiHandler(jobs)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		return resp
	}
	const path = "/v1/snapshots/book/approval-email"
	const email = "reader@example.com"
	for range 2 {
		if resp := request("POST", path, `{"email":"reader@example.com"}`); resp.Code != 204 {
			t.Fatal(resp.Code, resp.Body.String())
		}
	}
	if len(record.ApprovalEmails) != 1 || record.PendingEmail() != "" {
		t.Fatal("duplicate request or premature notification")
	}
	view := request("GET", "/v1/snapshots/book/view", "").Body.String()
	if strings.Contains(view, email) || !strings.Contains(view, `"approvalEmailAvailable":true`) {
		t.Fatal("incorrect public snapshot response")
	}
	record.Reviewed = true
	record.ReviewBasis = "verified"
	if record.PendingEmail() != "pending" {
		t.Fatal("approval did not queue notification")
	}
	if resp := request("POST", path, `{"email":"reader@example.com"}`); resp.Code != 409 {
		t.Fatal("accepted a request after approval")
	}
	calls := 0
	send := func(_ context.Context, from, to, subject, plain, markup string) error {
		calls++
		if to != email || !strings.Contains(plain, "1 volume · 80 pages") || !strings.Contains(markup, "1 volume · 80 pages") || !strings.Contains(markup, "View book and PDFs") || !strings.Contains(plain, "https://usesourcebound.com/snapshot.html?id=book") || !strings.Contains(markup, "A &amp; B") {
			t.Fatal("incorrect notification")
		}
		if calls == 1 {
			return errors.New("temporary failure")
		}
		return nil
	}
	if jobs.sendApprovalEmail(t.Context(), record.ID, send) == nil {
		t.Fatal("expected failed send")
	}
	if err := jobs.sendApprovalEmail(t.Context(), record.ID, send); err != nil || calls != 1 {
		t.Fatal("duplicate during lease")
	}
	record.ApprovalEmails[email] = time.Now().Unix() - 1
	for range 2 {
		if err := jobs.sendApprovalEmail(t.Context(), record.ID, send); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 || len(record.ApprovalEmails) != 0 || record.PendingEmail() != "" {
		t.Fatal("delivery not finalized")
	}
}
