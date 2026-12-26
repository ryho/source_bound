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

func TestSharedHomepage(t *testing.T) {
	handler := apiHandler(nil)
	for _, path := range []string{"/", "/footer.js", "/footer.css", "/recover.js", "/featured.html", "/featured.js"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("%s returned %d", path, response.Code)
		}
		if path == "/" && !strings.Contains(response.Body.String(), `id="recover-form"`) {
			t.Fatalf("%s did not serve the shared homepage", path)
		}
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/?repository=owner%2Frepo", nil))
	if response.Code != http.StatusOK || response.Header().Get("Location") != "" {
		t.Fatalf("homepage with obsolete query parameter: %d %q", response.Code, response.Header().Get("Location"))
	}
}

func TestRetiredRoutesReturnNotFound(t *testing.T) {
	handler := apiHandler(&repositoryJobs{})
	for _, path := range []string{"/site/", "/repositories", "/prints/owner/repo", "/orders/example", "/repositories/example/pdf", "/repositories/example/volumes/1/pdf", "/v1/render", "/v1/recover"} {
		method := http.MethodGet
		if strings.HasPrefix(path, "/v1/") {
			method = http.MethodPost
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(method, path, nil))
		if response.Code != http.StatusNotFound {
			t.Fatalf("%s %s returned %d", method, path, response.Code)
		}
	}
}

func TestAdminLandingRedirect(t *testing.T) {
	handler := apiHandler(&repositoryJobs{adminPassword: "test-password"})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest("GET", "/admin", nil))
	if response.Code != http.StatusTemporaryRedirect || response.Header().Get("Location") != "/admin/" {
		t.Fatalf("admin redirect: %d %q", response.Code, response.Header().Get("Location"))
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest("GET", "/admin/", nil))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("admin landing page without credentials: %d", response.Code)
	}
}

func TestNewRepositoryPageCanGeneratePDFs(t *testing.T) {
	endpoint := os.Getenv("SOURCEBOUND_TEST_DYNAMODB_ENDPOINT")
	if endpoint == "" {
		t.Skip("DynamoDB Local endpoint not configured")
	}
	t.Setenv("SOURCEBOUND_DYNAMODB_ENDPOINT", endpoint)
	t.Setenv("SOURCEBOUND_DYNAMODB_TABLE", "sourcebound-tests")
	store, err := openDynamo(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	jobs := &repositoryJobs{store: store}
	handler := apiHandler(jobs)
	slug := "navigation/" + rand.Text()
	repositoryURL := "https://github.com/" + slug
	page := httptest.NewRecorder()
	handler.ServeHTTP(page, httptest.NewRequest("GET", "/v1/prints?"+url.Values{"repository": {repositoryURL}}.Encode(), nil))
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), repositoryURL) {
		t.Fatalf("new repository history: %d %s", page.Code, page.Body.String())
	}
	request := httptest.NewRequest("POST", "/v1/repositories", strings.NewReader(`{"repositoryUrl":"`+repositoryURL+`","edition":"full"}`))
	request.Header.Set("Content-Type", "application/json")
	submitted := httptest.NewRecorder()
	handler.ServeHTTP(submitted, request)
	if submitted.Code != 202 {
		t.Fatalf("submission: %d %s", submitted.Code, submitted.Body.String())
	}
	var job struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(submitted.Body.Bytes(), &job); err != nil {
		t.Fatal(err)
	}
	saved, err := jobs.find(context.Background(), job.ID)
	if err != nil || saved.status != "queued" || saved.repository != slug {
		t.Fatalf("queued job: %+v %v", saved, err)
	}
	// Keep the shared test table free of jobs that another test worker could claim.
	if err := store.update(context.Background(), "snapshot", job.ID, func(r *storedRecord) error { r.Status = "failed"; r.Message = "navigation test complete"; return nil }); err != nil {
		t.Fatal(err)
	}
}
