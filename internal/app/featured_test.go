package app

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

	"google.golang.org/protobuf/encoding/protojson"

	apiv1 "sourcebound/api/v1"
	licensepkg "sourcebound/internal/license"
	storepkg "sourcebound/internal/store"
)

func TestDynamoFeaturedPrints(t *testing.T) {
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
	jobs := &application{store: store, adminPassword: "featured-test-password"}
	handler := apiHandler(jobs)
	var ids []string
	for _, approved := range []bool{true, true, false} {
		r := storepkg.StoredRecord{ID: rand.Text(), Kind: "snapshot", Status: "ready", Repository: "test/featured", PrintPages: []int{32}}
		if approved {
			r.License = licensepkg.LicenseAssessment{Status: licensepkg.LicenseCandidate, ID: "MIT", ExactRootMatch: true, NoticesIncluded: true}
		}
		if err := store.Put(ctx, &r); err != nil {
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
	var result apiv1.FeaturedBooks
	if err := protojson.Unmarshal(resp.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	prints := result.Prints
	if len(prints) != 1 || prints[0].Id != ids[1] {
		t.Fatalf("unexpected homepage prints: %+v", prints)
	}
}

func TestFeaturedJSONRoundTrip(t *testing.T) {
	record := storepkg.StoredRecord{ID: "first", Repository: "test/book", SHA: "abc", Status: "ready", PrintPages: []int{32}, Reviewed: true, ReviewBasis: "approved"}
	other := record
	other.ID = "second"
	snapshots := []storepkg.StoredRecord{record, other}
	book := featuredBookJSON{Link: "https://github.com/test/book", SHA: "abc", Snapshot: "first", FeaturedCopy: storepkg.FeaturedCopy{Title: "A & B", Subtitle: "Edition", Description: "First line\nSecond line"}}
	data, err := json.Marshal([]featuredBookJSON{book})
	if err != nil {
		t.Fatal(err)
	}
	selection, err := importFeatured(string(data), snapshots)
	if err != nil || len(selection.FeaturedIDs) != 1 || selection.FeaturedIDs[0] != record.ID || selection.FeaturedItemCopy[record.ID] != book.FeaturedCopy {
		t.Fatalf("round trip: %+v, %v", selection, err)
	}
	const bySHA = `[{ "link":"https://github.com/test/book", "sha":"abc" }]`
	if _, err := importFeatured(bySHA, snapshots); err == nil {
		t.Fatal("accepted ambiguous snapshot")
	}
	if _, err := importFeatured(bySHA, snapshots[:1]); err != nil {
		t.Fatal(err)
	}
	snapshots[0].Reviewed = false
	if _, err := importFeatured(string(data), snapshots); err == nil {
		t.Fatal("accepted unapproved snapshot")
	}
}
