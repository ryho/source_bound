package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestDynamoFeaturedPrints(t *testing.T) {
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
	jobs := &repositoryJobs{store: store, adminPassword: "featured-test-password"}
	handler := apiHandler(jobs)
	var ids []string
	for _, approved := range []bool{true, true, false} {
		r := storedRecord{ID: rand.Text(), Kind: "snapshot", Status: "ready", Repository: "test/featured", PrintPages: []int{32}}
		if approved {
			r.License = licenseAssessment{Status: licenseCandidate, ID: "MIT", ExactRootMatch: true, NoticesIncluded: true}
		}
		if err := store.put(ctx, &r); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	post := func(action, id string, auth bool) int {
		body := url.Values{"snapshot": {id}, "action": {action}, "review_token": {jobs.adminReviewToken(featuredAdminPath)}}
		req := httptest.NewRequest(http.MethodPost, featuredAdminPath, strings.NewReader(body.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if auth {
			req.SetBasicAuth("admin", jobs.adminPassword)
		}
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		return resp.Code
	}
	if code := post("add", ids[0], false); code != 401 {
		t.Fatalf("unauthenticated add returned %d", code)
	}
	if code := post("add", ids[2], true); code != 409 {
		t.Fatalf("unapproved add returned %d", code)
	}
	for _, id := range ids[:2] {
		if code := post("add", id, true); code != 303 {
			t.Fatalf("add returned %d", code)
		}
	}
	if code := post("up", ids[1], true); code != 303 {
		t.Fatalf("move returned %d", code)
	}
	if code := post("remove", ids[0], true); code != 303 {
		t.Fatalf("remove returned %d", code)
	}
	resp := httptest.NewRecorder()
	handler.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/v1/featured", nil))
	var prints []featuredPrint
	if err := json.Unmarshal(resp.Body.Bytes(), &prints); err != nil {
		t.Fatal(err)
	}
	if len(prints) != 1 || prints[0].ID != ids[1] {
		t.Fatalf("unexpected homepage prints: %+v", prints)
	}
}
