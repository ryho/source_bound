package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

func TestSavedCoverPreviews(t *testing.T) {
	book := storedRecord{ID: "current", Kind: "snapshot", Repository: "Author/Book", Status: "ready", SHA: strings.Repeat("a", 40), CommitDate: "2026-12-01T01:00:00Z", Options: editionOptions{CoverColor: "teal"}, PrintPages: []int{800, 56}, Reviewed: true, ReviewBasis: "approved"}
	item := func(r storedRecord) string {
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf(`{"data":{"S":%q}}`, data)
	}
	older, held := book, book
	older.ID, older.SHA = "older", strings.Repeat("b", 40)
	held.ID, held.Reviewed = "held", false
	client := &http.Client{Transport: dynamoCheckoutTransport(func(r *http.Request) (*http.Response, error) {
		var response string
		switch r.Header.Get("X-Amz-Target") {
		case "DynamoDB_20120810.Query":
			response = fmt.Sprintf(`{"Items":[%s,%s,%s]}`, item(older), item(book), item(held))
		case "DynamoDB_20120810.GetItem":
			response = fmt.Sprintf(`{"Item":%s}`, item(book))
		default:
			t.Fatal(r.Header)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response)), Header: make(http.Header)}, nil
	})}
	store := &dynamoStore{table: "books", client: dynamodb.New(dynamodb.Options{Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""), HTTPClient: client})}
	handler := apiHandler(&repositoryJobs{store: store, enforceLicense: true})
	get := func(path string, out any) {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	var history struct{ Prints []historyPrint }
	get("/v1/prints?repository=https://github.com/author/book", &history)
	var snapshot struct{ CoverPreview *coverPreview }
	get("/v1/repositories/current/view", &snapshot)
	if len(history.Prints) != 3 || history.Prints[0].CoverPreview != nil || history.Prints[2].CoverPreview != nil {
		t.Fatal("unexpected history previews")
	}
	got := history.Prints[1].CoverPreview
	if got == nil || snapshot.CoverPreview == nil || *got != *snapshot.CoverPreview {
		t.Fatal("previews differ")
	}
	if got.Owner != "Author" || got.Name != "Book" || got.Volumes != 2 || got.Color != "teal" || got.Date != "December 2026" || got.OrnamentPath != makeOrnament(book.Repository, book.SHA, 1).svgPath() {
		t.Fatal("preview does not match saved cover")
	}
	book = held
	snapshot.CoverPreview = nil
	get("/v1/repositories/held/view", &snapshot)
	if snapshot.CoverPreview != nil {
		t.Fatal("held snapshot exposed a preview")
	}
}
