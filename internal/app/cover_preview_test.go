package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sourcebound/internal/testutil"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	apiv1 "sourcebound/api/v1"
	coverpkg "sourcebound/internal/cover"
	editionpkg "sourcebound/internal/edition"
	storepkg "sourcebound/internal/store"
)

func TestSavedCoverPreviews(t *testing.T) {
	book := storepkg.StoredRecord{ID: "current", Kind: "snapshot", Repository: "Author/Book", Status: "ready", SHA: strings.Repeat("a", 40), CommitDate: "2026-12-01T01:00:00Z", Options: editionpkg.EditionOptions{CoverColor: "teal"}, PrintPages: []int{800, 56}, Reviewed: true, ReviewBasis: "approved"}
	item := func(r storepkg.StoredRecord) string {
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf(`{"data":{"S":%q}}`, data)
	}
	older, held := book, book
	older.ID, older.SHA = "older", strings.Repeat("b", 40)
	held.ID, held.Reviewed = "held", false
	client := &http.Client{Transport: testutil.RoundTripper(func(r *http.Request) (*http.Response, error) {
		var response string
		switch r.Header.Get("X-Amz-Target") {
		case "DynamoDB_20120810.Query":
			response = fmt.Sprintf(`{"Items":[%s,%s,%s]}`, item(older), item(book), item(held))
		case "DynamoDB_20120810.GetItem":
			key, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			record := book
			if strings.Contains(string(key), "site#featured") {
				record = storepkg.StoredRecord{Kind: "site", ID: "featured", FeaturedIDs: []string{book.ID}}
			}
			response = fmt.Sprintf(`{"Item":%s}`, item(record))
		default:
			t.Fatal(r.Header)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response)), Header: make(http.Header)}, nil
	})}
	store := &storepkg.DynamoStore{Table: "books", Client: dynamodb.New(dynamodb.Options{Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""), HTTPClient: client})}
	handler := apiHandler(&application{store: store, enforceLicense: true})
	get := func(path string, out proto.Message) {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		if err := protojson.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	var history apiv1.RepositoryHistory
	get("/v1/prints?repository=https://github.com/author/book", &history)
	var snapshot apiv1.SnapshotView
	get("/v1/snapshots/current/view", &snapshot)
	if snapshot.GetJob().GetId() != "current" || snapshot.Repository != book.Repository {
		t.Fatal("snapshot view is missing job or repository")
	}
	if !snapshot.Featured {
		t.Fatal("selected snapshot missing featured status")
	}
	if len(history.Prints) != 3 || history.Prints[0].CoverPreview != nil || history.Prints[2].CoverPreview != nil {
		t.Fatal("unexpected history previews")
	}
	got := history.Prints[1].CoverPreview
	if got == nil || snapshot.CoverPreview == nil || !proto.Equal(got, snapshot.CoverPreview) {
		t.Fatal("previews differ")
	}
	if got.Owner != "Author" || got.Name != "Book" || got.Volumes != 2 || got.Color != "teal" || got.Date != "December 2026" || got.OrnamentPath != coverpkg.MakeOrnament(book.Repository, book.SHA, 1).SvgPath() {
		t.Fatal("preview does not match saved cover")
	}
	var featured apiv1.FeaturedBooks
	get("/v1/featured?covers=true", &featured)
	if len(featured.Prints) != 1 || !proto.Equal(featured.Prints[0].CoverPreview, got) {
		t.Fatal("featured cover differs from snapshot")
	}
	get("/v1/featured", &featured)
	if len(featured.Prints) != 1 || featured.Prints[0].CoverPreview != nil {
		t.Fatal("homepage should omit cover data")
	}
	book = held
	get("/v1/featured?covers=true", &featured)
	if len(featured.Prints) != 0 {
		t.Fatal("unapproved featured book was visible")
	}
	snapshot.CoverPreview = nil
	get("/v1/snapshots/held/view", &snapshot)
	if snapshot.Featured {
		t.Fatal("held snapshot exposed featured status")
	}
	if snapshot.CoverPreview != nil {
		t.Fatal("held snapshot exposed a preview")
	}
}

func TestSnapshotAdminLink(t *testing.T) {
	jobs := &application{adminPassword: "test-password"}
	admin := httptest.NewRequest("GET", "https://example.org/admin/", nil)
	admin.SetBasicAuth("admin", jobs.adminPassword)
	response := httptest.NewRecorder()
	jobs.orderAdmin(func(http.ResponseWriter, *http.Request) {})(response, admin)
	cookies := response.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("missing admin hint")
	}
	view := httptest.NewRequest("GET", "https://example.org/v1/snapshots/current/view", nil)
	if jobs.showAdminLink(view) {
		t.Fatal("anonymous visitor saw link")
	}
	view.AddCookie(cookies[0])
	if !jobs.showAdminLink(view) || jobs.isAdmin(view) {
		t.Fatal("hint must show link only")
	}
	jobs.adminPassword = "changed"
	if jobs.showAdminLink(view) {
		t.Fatal("old hint survived password change")
	}
}
