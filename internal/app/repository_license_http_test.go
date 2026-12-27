package app

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	licensepkg "sourcebound/internal/license"
	snapshotpkg "sourcebound/internal/snapshot"
	storepkg "sourcebound/internal/store"
)

func TestDynamoManualLicenseApproval(t *testing.T) {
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
	snapshot := storepkg.StoredRecord{ID: rand.Text(), Kind: "snapshot", Repository: "example/test", Status: "ready", SHA: "fixture", PrintPages: []int{32}, License: licensepkg.LicenseAssessment{Status: licensepkg.LicenseMissing}}
	if err := store.Put(ctx, &snapshot); err != nil {
		t.Fatal(err)
	}
	jobs := &application{store: store, adminPassword: "test-admin", enforceLicense: true}
	handler := apiHandler(jobs)
	path := "/admin/licenses/" + snapshot.ID
	request := func(method, path, body string, admin bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://api.example"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if admin {
			req.SetBasicAuth("admin", "test-admin")
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		return res
	}
	page := request(http.MethodGet, path, "", true)
	if page.Code != 200 || !strings.Contains(page.Body.String(), "Approve this snapshot") {
		t.Fatal(page.Code, page.Body.String())
	}
	if res := request(http.MethodPost, path, "confirmed=yes&scope=at-cost&basis=Written+permission", true); res.Code != 403 {
		t.Fatal(res.Code)
	}
	token := "&review_token=" + jobs.adminReviewToken(path)
	if !strings.Contains(page.Body.String(), jobs.adminReviewToken(path)) {
		t.Fatal("approval token missing from form")
	}
	form := "confirmed=yes&scope=at-cost&basis=Written+permission" + token
	if res := request(http.MethodPost, path, form, false); res.Code != 401 {
		t.Fatal(res.Code)
	}
	if res := request(http.MethodPost, path, "confirmed=yes&scope=at-cost"+token, true); res.Code != 400 {
		t.Fatal(res.Code)
	}
	if res := request(http.MethodPost, path, form, true); res.Code != 303 {
		t.Fatal(res.Code, res.Body.String())
	}
	if res := request(http.MethodPost, path+"/pricing", "pricing=standard&review_token="+jobs.adminReviewToken(path+"/pricing"), true); res.Code != 409 {
		t.Fatal(res.Code)
	}
	record, err := store.Get(ctx, "snapshot", snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !record.AtCost || !record.ReviewAtCostOnly || !snapshotpkg.JobFromRecord(record).CanDistribute(true) || record.ReviewBasis != "Written permission" || record.ReviewedAt == 0 {
		t.Fatalf("approval not saved correctly: %+v", record)
	}
}

func TestLicenseFeaturedBadge(t *testing.T) {
	selection := storepkg.StoredRecord{FeaturedIDs: []string{"chosen"}}
	record := storepkg.StoredRecord{ID: "chosen", Repository: "example/project", Status: "ready", PrintPages: []int{32}, Reviewed: true, ReviewBasis: "permission"}
	for _, tc := range []struct{ id, status, want string }{
		{"chosen", "ready", "Featured"},
		{"other", "ready", ""},
		{"chosen", snapshotDeleting, "Featured · hidden"},
	} {
		record.ID, record.Status = tc.id, tc.status
		label := featuredLabel(selection, record)
		if label != tc.want {
			t.Fatalf("got %q, want %q", label, tc.want)
		}
		var out strings.Builder
		if err := licensesTemplate.ExecuteTemplate(&out, "featured-badge", label); err != nil {
			t.Fatal(err)
		}
		if (tc.want == "") != (out.Len() == 0) || !strings.Contains(out.String(), tc.want) {
			t.Fatal(out.String())
		}
	}
}
