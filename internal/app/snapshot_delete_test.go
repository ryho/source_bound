package app

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	storepkg "sourcebound/internal/store"
)

func TestDynamoDeleteSnapshot(t *testing.T) {
	endpoint := os.Getenv("SOURCEBOUND_TEST_DYNAMODB_ENDPOINT")
	if endpoint == "" {
		t.Skip("DynamoDB Local endpoint not configured")
	}
	t.Setenv("SOURCEBOUND_DYNAMODB_ENDPOINT", endpoint)
	t.Setenv("SOURCEBOUND_DYNAMODB_TABLE", "sourcebound-delete-test-"+rand.Text())
	ctx := context.Background()
	store, err := storepkg.OpenDynamo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	artifacts := &storepkg.LocalArtifacts{Dir: t.TempDir()}
	jobs := &application{store: store, artifacts: artifacts, adminPassword: "snapshot-delete-test-password"}
	handler := apiHandler(jobs)
	id, keptID := rand.Text(), rand.Text()
	paths := []string{
		storepkg.ArtifactKey("snapshots/"+id+"/attempt-1", 1, "interior"),
		storepkg.ArtifactKey("snapshots/"+id+"/attempt-2", 1, "cover"),
		storepkg.ArtifactKey("snapshots/"+keptID+"/attempt-1", 1, "interior"),
	}
	for _, path := range paths {
		if err := artifacts.Put(ctx, path, []byte("test PDF")); err != nil {
			t.Fatal(err)
		}
	}
	quoteID := rand.Text()
	for _, record := range []storepkg.StoredRecord{
		{ID: id, Kind: "snapshot", Status: "ready", Repository: "test/snapshot-delete"},
		{ID: keptID, Kind: "snapshot", Status: "ready", Repository: "test/snapshot-delete"},
		{ID: "featured", Kind: "site", FeaturedIDs: []string{id, keptID}, FeaturedItemCopy: map[string]storepkg.FeaturedCopy{id: {Title: "Removed"}}},
		{ID: rand.Text(), Kind: "order", Snapshot: id, Session: "cs_test_expired", SessionExpires: time.Now().Add(-2 * time.Hour).Unix()},
		{ID: quoteID, Kind: "order", Snapshot: id, QuoteExpires: time.Now().Add(time.Hour).Unix()},
		{ID: rand.Text(), Kind: "order", Snapshot: keptID, Session: "cs_test_order"},
	} {
		if err := store.Put(ctx, &record); err != nil {
			t.Fatal(err)
		}
	}
	post := func(snapshot, token string, auth bool) *httptest.ResponseRecorder {
		path := "/admin/licenses/" + snapshot + "/delete"
		if token == "valid" {
			token = jobs.adminReviewToken(path)
		}
		body := url.Values{"review_token": {token}, "confirm_delete": {"yes"}}
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if auth {
			req.SetBasicAuth("admin", jobs.adminPassword)
		}
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		return resp
	}
	if resp := post(id, "valid", false); resp.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated deletion returned %d", resp.Code)
	}
	if resp := post(id, "invalid", true); resp.Code != http.StatusForbidden {
		t.Fatalf("deletion with invalid form token returned %d", resp.Code)
	}
	if resp := post(keptID, "valid", true); resp.Code != http.StatusConflict {
		t.Fatalf("deletion with a checkout returned %d: %s", resp.Code, resp.Body.String())
	}
	if resp := post(id, "valid", true); resp.Code != http.StatusSeeOther {
		t.Fatalf("snapshot deletion returned %d: %s", resp.Code, resp.Body.String())
	}
	for _, record := range []struct{ kind, id string }{{"snapshot", id}, {"order", quoteID}} {
		if _, err := store.Get(ctx, record.kind, record.id); !errors.Is(err, storepkg.ErrNotFound) {
			t.Fatalf("deleted %s still exists: %v", record.kind, err)
		}
	}
	for _, path := range paths[:2] {
		if _, err := artifacts.Get(ctx, path); !os.IsNotExist(err) {
			t.Fatalf("deleted PDF still exists: %v", err)
		}
	}
	if _, err := artifacts.Get(ctx, paths[2]); err != nil {
		t.Fatalf("unrelated PDF disappeared: %v", err)
	}
	settings, err := store.Get(ctx, "site", "featured")
	if err != nil || len(settings.FeaturedIDs) != 1 || settings.FeaturedIDs[0] != keptID || len(settings.FeaturedItemCopy) != 0 {
		t.Fatalf("featured selection after deletion: %v, %v", settings.FeaturedIDs, err)
	}
}
