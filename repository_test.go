package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	apiv1 "sourcebound/api/v1"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type archiveTransport func(*http.Request) (*http.Response, error)

func (transport archiveTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func repositoryArchiveFixture(t *testing.T) []byte {
	t.Helper()
	var compressed bytes.Buffer
	gzipWriter := gzip.NewWriter(&compressed)
	archive := tar.NewWriter(gzipWriter)
	if err := archive.WriteHeader(&tar.Header{
		Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader,
		PAXRecords: map[string]string{"comment": "archive metadata"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct{ name, data string }{
		{"example-project-sha/src/main.go", "package main\n"},
		{"example-project-sha/README.md", "# Example\n"},
		{"example-project-sha/logo.png", "\x89PNG\x00"},
	} {
		err := archive.WriteHeader(&tar.Header{Name: entry.name, Mode: 0600, Size: int64(len(entry.data))})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(archive, entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}

func repositoryResponse(handler http.Handler, method, path, contentType string, payload []byte) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, bytes.NewReader(payload))
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestRepositoryWorkerAndPermalinkSurviveRestart(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "jobs.sqlite")
	first, err := openRepositoryJobs(filename)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { first.db.Close() })
	handler := apiHandler(first)
	response := repositoryResponse(handler, "POST", "/v1/repositories", "application/json",
		[]byte(`{"repositoryUrl":"https://github.com/example/project"}`))
	var submission apiv1.RepositoryJob
	if err := protojson.Unmarshal(response.Body.Bytes(), &submission); err != nil ||
		response.Code != http.StatusAccepted || submission.GetStatus() != "queued" ||
		submission.GetPermalink() == "" || response.Header().Get("Location") != submission.GetPermalink() {
		t.Fatalf("expected a queued job and permalink, got %d: %s (%v)", response.Code, response.Body, err)
	}
	response = repositoryResponse(handler, "GET", submission.GetPermalink(), "", nil)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Queued") {
		t.Fatalf("expected a queued status page, got %d: %s", response.Code, response.Body)
	}
	response = repositoryResponse(handler, "GET", submission.GetPermalink()+"/pdf", "", nil)
	if response.Code != http.StatusNotFound {
		t.Fatalf("unfinished job advertised a PDF: %d", response.Code)
	}

	// Simulate an interrupted worker and an expired lease before reopening the database.
	interrupted, err := first.claim(t.Context())
	if err != nil || interrupted.id != submission.GetId() {
		t.Fatalf("claim submitted job: %v", err)
	}
	if _, err := first.db.Exec("UPDATE repository_jobs SET lease_until = 0 WHERE id = ?", interrupted.id); err != nil {
		t.Fatal(err)
	}
	if err := first.db.Close(); err != nil {
		t.Fatal(err)
	}

	restarted, err := openRepositoryJobs(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.db.Close()
	started, release := make(chan string, 1), make(chan struct{})
	archive := repositoryArchiveFixture(t)
	const commitSHA = "0123456789abcdef0123456789abcdef01234567"
	client := &http.Client{Transport: archiveTransport(func(request *http.Request) (*http.Response, error) {
		var metadata string
		switch request.URL.Path {
		case "/repos/example/project":
			metadata = `{"default_branch":"release/book"}`
		case "/repos/example/project/commits":
			if request.URL.Query().Get("sha") != "release/book" || request.URL.Query().Get("per_page") != "1" {
				t.Errorf("unexpected commit lookup query: %s", request.URL)
			}
			metadata = `[{"sha":"` + commitSHA + `","commit":{"committer":{"date":"2026-01-02T15:04:00Z"}}}]`
		}
		if metadata != "" {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(metadata))}, nil
		}
		select {
		case started <- request.URL.String():
		case <-request.Context().Done():
			return nil, request.Context().Err()
		}
		select {
		case <-request.Context().Done():
			return nil, request.Context().Err()
		case <-release:
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(archive))}, nil
		}
	})}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		restarted.run(ctx, client)
	}()
	defer func() {
		cancel()
		<-done
	}()
	select {
	case got := <-started:
		if got != "https://api.github.com/repos/example/project/tarball/"+commitSHA {
			t.Fatalf("unexpected GitHub archive URL %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not resume the interrupted job")
	}
	handler = apiHandler(restarted)
	infoPath := "/v1/repositories/" + submission.GetId()
	response = repositoryResponse(handler, "GET", infoPath, "", nil)
	var status apiv1.RepositoryJob
	if err := protojson.Unmarshal(response.Body.Bytes(), &status); err != nil || status.GetStatus() != "running" {
		t.Fatalf("expected running status, got %s (%v)", response.Body, err)
	}
	close(release)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.After(5 * time.Second)
	for status.GetStatus() == "running" {
		select {
		case <-ticker.C:
			response = repositoryResponse(handler, "GET", infoPath, "", nil)
			if err := protojson.Unmarshal(response.Body.Bytes(), &status); err != nil {
				t.Fatal(err)
			}
		case <-timeout:
			t.Fatal("worker did not finish")
		}
	}
	if status.GetStatus() != "ready" || status.GetSourceFiles() != 2 ||
		status.GetSkippedFiles() != 1 || status.GetFinishedAt() == "" || status.GetPdfUrl() == "" ||
		status.GetBranch() != "release/book" || status.GetCommitSha() != commitSHA ||
		status.GetCommitDate() != "2026-01-02T15:04:00Z" {
		t.Fatalf("expected a completed repository and counts, got %s", &status)
	}

	reader, err := openRepositoryJobs(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.db.Close()
	handler = apiHandler(reader)
	response = repositoryResponse(handler, "GET", submission.GetPermalink(), "", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("expected a finished job at the same permalink, got %d", response.Code)
	}
	for _, value := range []string{"Download PDF", "release/book", commitSHA, "Jan 2, 2026 at 3:04 PM UTC", "What counts as a skipped entry?"} {
		if !strings.Contains(response.Body.String(), value) {
			t.Errorf("repository details missing %q", value)
		}
	}
	response = repositoryResponse(handler, "GET", status.GetPdfUrl(), "", nil)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/pdf" ||
		!bytes.HasPrefix(response.Body.Bytes(), []byte("%PDF-")) {
		t.Fatalf("stored PDF could not be downloaded: %d", response.Code)
	}
	if tool, err := exec.LookPath("pdftotext"); err == nil {
		pdf := filepath.Join(t.TempDir(), "edition.pdf")
		if err := os.WriteFile(pdf, response.Body.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		text, err := exec.Command(tool, "-layout", pdf, "-").Output()
		if err != nil {
			t.Fatal(err)
		}
		pages := strings.Split(strings.TrimSpace(string(text)), "\f")
		if len(pages) != 6 || !strings.Contains(pages[0], "Repository source edition") ||
			!strings.Contains(pages[1], commitSHA) || !strings.Contains(pages[1], "release/book") ||
			!strings.Contains(pages[1], "Jan 2, 2026 at 3:04 PM UTC") ||
			!strings.Contains(pages[2], "Table of contents") ||
			!strings.Contains(pages[2], "README.md") || !strings.Contains(pages[2], "src/main.go") ||
			!strings.Contains(pages[3], "SB3 CALIBRATION") ||
			!strings.Contains(pages[4], "README.md") || !strings.Contains(pages[5], "src/main.go") ||
			!strings.Contains(strings.ReplaceAll(pages[4], " ", ""), "5/6") ||
			!strings.Contains(strings.ReplaceAll(pages[5], " ", ""), "6/6") {
			t.Fatalf("unexpected front matter or source page order:\n%s", text)
		}
		if bytes.Count(response.Body.Bytes(), []byte("/Dest [")) != 2 {
			t.Fatal("expected an internal PDF link for each source file")
		}
	}
}

func TestRepositoryMigrationKeepsExistingArtifacts(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "previous.sqlite")
	previous, err := sql.Open("sqlite", filename)
	if err != nil {
		t.Fatal(err)
	}
	defer previous.Close()
	if _, err := previous.Exec(initialRepositorySchema); err != nil {
		t.Fatal(err)
	}
	artifact := []byte("%PDF-existing")
	if _, err := previous.Exec(`INSERT INTO repository_jobs (id, repository, status, pdf)
		VALUES ('previous-id', 'example/previous', 'ready', ?)`, artifact); err != nil {
		t.Fatal(err)
	}
	if err := previous.Close(); err != nil {
		t.Fatal(err)
	}
	jobs, err := openRepositoryJobs(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.db.Close()
	job, err := jobs.find(t.Context(), "previous-id")
	if err != nil || job.status != "ready" || job.commitSHA != "" {
		t.Fatalf("migration changed existing job data: %+v (%v)", job, err)
	}
	_, pdf, err := jobs.pdf(t.Context(), "previous-id")
	if err != nil || !bytes.Equal(pdf, artifact) {
		t.Fatalf("migration changed the existing PDF: %q (%v)", pdf, err)
	}
}

func TestRepositorySubmissionValidation(t *testing.T) {
	jobs, err := openRepositoryJobs(filepath.Join(t.TempDir(), "jobs.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.db.Close()
	handler := apiHandler(jobs)
	for _, link := range []string{
		"https://github.com.evil.example/owner/repo", "https://user@github.com/owner/repo",
		"https://github.com:443/owner/repo", "https://github.com/owner/repo/tree/main",
		"https://github.com/owner/%2e%2e",
	} {
		wire, err := proto.Marshal(&apiv1.SubmitRepository{RepositoryUrl: link})
		if err != nil {
			t.Fatal(err)
		}
		response := repositoryResponse(handler, "POST", "/v1/repositories", "application/proto", wire)
		if response.Code != http.StatusBadRequest {
			t.Errorf("accepted invalid GitHub link %q: %d", link, response.Code)
		}
	}
	wire, err := proto.Marshal(&apiv1.SubmitRepository{RepositoryUrl: "https://github.com/Owner/Repo.git"})
	if err != nil {
		t.Fatal(err)
	}
	response := repositoryResponse(handler, "POST", "/v1/repositories", "application/proto", wire)
	if response.Code != http.StatusAccepted || !strings.Contains(response.Body.String(), "https://github.com/Owner/Repo") {
		t.Fatalf("valid Protobuf submission failed: %d: %s", response.Code, response.Body)
	}
}

func TestRepositoryLookupAndPinnedSnapshot(t *testing.T) {
	jobs, err := openRepositoryJobs(filepath.Join(t.TempDir(), "jobs.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.db.Close()
	const sha = "0123456789abcdef0123456789abcdef01234567"
	jobs.github = &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"default_branch":"main"}`
		if strings.HasSuffix(r.URL.Path, "/commits") {
			body = `[{"sha":"` + sha + `","commit":{"committer":{"date":"2026-01-02T15:04:00Z"}}}]`
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	handler := apiHandler(jobs)
	const path = "/v1/repositories/lookup?url=https://github.com/Owner/Repo"
	lookup := func() *apiv1.RepositoryLookup {
		t.Helper()
		response := repositoryResponse(handler, "GET", path, "", nil)
		var result apiv1.RepositoryLookup
		if err := protojson.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != http.StatusOK {
			t.Fatalf("lookup failed: %d %s (%v)", response.Code, response.Body, err)
		}
		return &result
	}
	if result := lookup(); result.GetCurrentSha() != sha || result.GetSnapshot() != nil {
		t.Fatalf("unexpected initial lookup: %s", result)
	}
	submit := func(expected string) *httptest.ResponseRecorder {
		t.Helper()
		return repositoryResponse(handler, "POST", "/v1/repositories", "application/json",
			[]byte(`{"repositoryUrl":"https://github.com/owner/repo","expectedSha":"`+expected+`"}`))
	}
	if response := submit(strings.Repeat("a", 40)); response.Code != http.StatusConflict {
		t.Fatalf("stale SHA accepted: %d %s", response.Code, response.Body)
	}
	if response := submit(sha); response.Code != http.StatusAccepted {
		t.Fatalf("snapshot rejected: %d %s", response.Code, response.Body)
	}
	claim, err := jobs.claim(t.Context())
	if err != nil || claim.sha != sha || claim.branch != "main" || claim.date == "" {
		t.Fatalf("snapshot was not pinned: %+v (%v)", claim, err)
	}
	if _, err := jobs.db.Exec("UPDATE repository_jobs SET status = 'ready' WHERE id = ?", claim.id); err != nil {
		t.Fatal(err)
	}
	if result := lookup(); result.GetSnapshot().GetId() != claim.id {
		t.Fatalf("saved case-insensitive match missing: %s", result)
	}
}

func TestRepositoryPrintHistory(t *testing.T) {
	jobs, err := openRepositoryJobs(filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.db.Close()
	_, err = jobs.db.Exec(`
		INSERT INTO repository_jobs (id, repository, status, created_at) VALUES
			('older', 'Owner/Repo', 'ready', 1),
			('newer', 'owner/repo', 'queued', 2),
			('other', 'owner/unrelated', 'ready', 3)`)
	if err != nil {
		t.Fatal(err)
	}
	handler := apiHandler(jobs)
	redirect := httptest.NewRecorder()
	handler.ServeHTTP(redirect, httptest.NewRequest(http.MethodGet, "/repositories?url=https%3A%2F%2Fgithub.com%2FOwner%2FRepo", nil))
	if redirect.Code != http.StatusSeeOther || redirect.Header().Get("Location") != "/prints/Owner/Repo" {
		t.Fatalf("unexpected history redirect: %d %s", redirect.Code, redirect.Header().Get("Location"))
	}
	page := httptest.NewRecorder()
	handler.ServeHTTP(page, httptest.NewRequest(http.MethodGet, redirect.Header().Get("Location"), nil))
	body := page.Body.String()
	newer, older := strings.Index(body, "/repositories/newer"), strings.Index(body, "/repositories/older")
	if page.Code != http.StatusOK || newer < 0 || older <= newer || strings.Contains(body, "/repositories/other") {
		t.Fatalf("incorrect repository print history: %d %s", page.Code, body)
	}
}
