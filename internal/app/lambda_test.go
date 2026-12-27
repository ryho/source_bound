package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sourcebound/internal/testutil"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	editionpkg "sourcebound/internal/edition"
	licensepkg "sourcebound/internal/license"
	snapshotpkg "sourcebound/internal/snapshot"
	sourcepkg "sourcebound/internal/source"
	storepkg "sourcebound/internal/store"
	testutilpkg "sourcebound/internal/testutil"
)

func TestLambdaHTTPAdapter(t *testing.T) {
	handler := newLambdaHandler(nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Query().Get("value") != "yes" {
			t.Errorf("request mismatch: %s", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	event := events.APIGatewayV2HTTPRequest{Version: "2.0", RawPath: "/v1/test", RawQueryString: "value=yes", RequestContext: events.APIGatewayV2HTTPRequestContext{DomainName: "example.test", HTTP: events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: "POST", Path: "/v1/test"}}}
	body, _ := json.Marshal(event)
	out, err := handler(context.Background(), body)
	if err != nil {
		t.Fatal(err)
	}
	response, ok := out.(events.APIGatewayV2HTTPResponse)
	if !ok || response.StatusCode != 201 || response.Body != `{"ok":true}` {
		t.Fatalf("response: %+v", out)
	}
}

func TestLambdaStreamRenderAndDownloadAuthorization(t *testing.T) {
	endpoint := os.Getenv("SOURCEBOUND_TEST_DYNAMODB_ENDPOINT")
	if endpoint == "" {
		t.Skip("DynamoDB Local endpoint not configured")
	}
	t.Setenv("SOURCEBOUND_DYNAMODB_ENDPOINT", endpoint)
	t.Setenv("SOURCEBOUND_DYNAMODB_TABLE", "sourcebound-lambda-"+strings.ToLower(rand.Text()))
	ctx := context.Background()
	store, err := storepkg.OpenDynamo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = store.Client.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: &store.Table}) })
	var compressed bytes.Buffer
	gz := gzip.NewWriter(&compressed)
	archive := tar.NewWriter(gz)
	for name, content := range map[string]string{"repo/LICENSE": testutilpkg.TestUnlicense, "repo/main.go": "package main\nfunc main() {}\n"} {
		if err := archive.WriteHeader(&tar.Header{Name: name, Size: int64(len(content)), Mode: 0600}); err != nil {
			t.Fatal(err)
		}
		_, _ = archive.Write([]byte(content))
	}
	_ = archive.Close()
	_ = gz.Close()
	calls := 0
	jobs := &application{store: store, artifacts: &storepkg.LocalArtifacts{Dir: t.TempDir()}, enforceLicense: true, github: &http.Client{Transport: testutil.RoundTripper(func(r *http.Request) (*http.Response, error) {
		calls++
		payload := `{"default_branch":"main"}`
		if strings.Contains(r.URL.Path, "/commits") {
			payload = `[{"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","commit":{"committer":{"date":"2026-01-01T00:00:00Z"}}}]`
		}
		body := io.NopCloser(strings.NewReader(payload))
		if strings.Contains(r.URL.Path, "/tarball/") {
			body = io.NopCloser(bytes.NewReader(compressed.Bytes()))
		}
		return &http.Response{StatusCode: 200, Body: body, Header: make(http.Header)}, nil
	})}}
	job, err := jobs.snapshots().Create(ctx, sourcepkg.RepositoryEdition{Repository: "test/lambda"}, editionpkg.EditionOptions{Mode: editionpkg.FullEdition})
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Get(ctx, "snapshot", job.Id)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(record)
	event := events.DynamoDBEvent{Records: []events.DynamoDBEventRecord{{EventSource: "aws:dynamodb", Change: events.DynamoDBStreamRecord{NewImage: map[string]events.DynamoDBAttributeValue{"data": events.NewStringAttribute(string(data))}}}}}
	raw, _ := json.Marshal(event)
	handler := newLambdaHandler(jobs, apiHandler(jobs))
	if _, err := handler(ctx, raw); err != nil {
		t.Fatal(err)
	}
	saved, err := jobs.snapshots().Find(ctx, job.Id)
	if err != nil || saved.Status != "ready" {
		t.Fatalf("render result %+v %v", saved, err)
	}
	before := calls
	if _, err := handler(ctx, raw); err != nil {
		t.Fatal(err)
	}
	if calls != before {
		t.Fatal("duplicate event regenerated artifacts")
	}
	indexed, err := store.ListRepository(ctx, "TEST/LAMBDA")
	if err != nil || len(indexed) != 1 {
		t.Fatalf("repository index: %d %v", len(indexed), err)
	}
	work, err := store.ListWork(ctx, "render")
	if err != nil || len(work) != 0 {
		t.Fatalf("finished snapshot remains queued: %v %v", work, err)
	}
	jobs.artifacts = &testRedirectStorage{}
	res := httptest.NewRecorder()
	apiHandler(jobs).ServeHTTP(res, httptest.NewRequest("GET", snapshotpkg.PrintFilePath(job.Id, 1)+"/interior.pdf", nil))
	if res.Code != 303 || !strings.HasPrefix(res.Header().Get("Location"), "https://files.example/") {
		t.Fatalf("redirect %d %s", res.Code, res.Body.String())
	}
	if err := store.Update(ctx, "snapshot", job.Id, func(r *storepkg.StoredRecord) error {
		r.License = licensepkg.LicenseAssessment{Status: licensepkg.LicenseMissing}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	res = httptest.NewRecorder()
	apiHandler(jobs).ServeHTTP(res, httptest.NewRequest("GET", snapshotpkg.PrintFilePath(job.Id, 1)+"/interior.pdf", nil))
	if res.Code != 403 || res.Header().Get("Location") != "" {
		t.Fatal("download bypassed license gate")
	}
}

type testRedirectStorage struct{}

func (*testRedirectStorage) Put(context.Context, string, []byte) error { return nil }

func (*testRedirectStorage) Get(context.Context, string) ([]byte, error) {
	panic("redirect fetched PDF through API")
}

func (*testRedirectStorage) DownloadURL(context.Context, string) (string, error) { return "", nil }

func (*testRedirectStorage) PublicDownloadURL(_ context.Context, key string) (string, error) {
	return "https://files.example/" + key, nil
}
