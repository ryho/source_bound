package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestExternalArtifactStorage(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var jobs *repositoryJobs
			var err error
			if backend == "postgres" {
				dsn := os.Getenv("SOURCEBOUND_TEST_POSTGRES_URL")
				if dsn == "" {
					t.Skip("set SOURCEBOUND_TEST_POSTGRES_URL to an isolated test database")
				}
				jobs, err = openPostgresRepositoryJobs(ctx, dsn)
			} else {
				jobs, err = openRepositoryJobs(filepath.Join(t.TempDir(), "artifacts.db"))
			}
			if err != nil {
				t.Fatal(err)
			}
			defer jobs.db.Close()
			objects := make(map[string][]byte)
			client := s3.NewFromConfig(aws.Config{
				Region: "us-east-1",
				Credentials: aws.CredentialsProviderFunc(func(_ context.Context) (aws.Credentials, error) {
					return aws.Credentials{AccessKeyID: "test-id", SecretAccessKey: "test-key"}, nil
				}),
				HTTPClient: &http.Client{Transport: checkoutTestTransport(func(r *http.Request) (*http.Response, error) {
					if r.URL.Host != "sourcebound-test.s3.us-east-1.amazonaws.com" || r.Header.Get("Authorization") == "" {
						t.Fatalf("unexpected S3 request: %s", r.URL)
					}
					switch r.Method {
					case http.MethodPut:
						data, err := io.ReadAll(r.Body)
						if err != nil {
							return nil, err
						}
						objects[r.URL.Path] = data
					case http.MethodGet:
						if _, exists := objects[r.URL.Path]; !exists {
							return nil, fmt.Errorf("object does not exist: %s", r.URL.Path)
						}
					default:
						t.Fatalf("unexpected method: %s", r.Method)
					}
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
						Body: io.NopCloser(bytes.NewReader(objects[r.URL.Path]))}, nil
				})},
			})
			jobs.artifacts = &s3Artifacts{bucket: "sourcebound-test", client: client, signer: s3.NewPresignClient(client)}
			edition := repositoryEdition{repository: "owner/repository"}
			job, err := jobs.create(ctx, edition, editionOptions{Mode: fullEdition})
			if err != nil {
				t.Fatal(err)
			}
			claim, err := jobs.claim(ctx)
			if err != nil || claim.id != job.id {
				t.Fatalf("claim: %+v %v", claim, err)
			}
			volumes := []repositoryVolume{
				{pdf: []byte("download 1"), printInterior: []byte("interior 1"), printCover: []byte("cover 1"), pages: 800, printPages: 800},
				{pdf: []byte("download 2"), printInterior: []byte("interior 2"), printCover: []byte("cover 2"), pages: 32, printPages: 32},
			}
			prefix := "snapshots/" + job.id + "/attempt-1"
			if err := jobs.uploadArtifacts(ctx, prefix, volumes); err != nil {
				t.Fatal(err)
			}
			if err := jobs.saveRepositoryVolumes(ctx, claim, volumes, "ready", "", 1, 0, edition, "", "[]", prefix, licenseAssessment{}); err != nil {
				t.Fatal(err)
			}
			saved, err := jobs.find(ctx, job.id)
			if err != nil || saved.artifactPrefix != prefix || len(saved.volumePages) != 2 {
				t.Fatalf("saved snapshot: %+v %v", saved, err)
			}
			var inlineBytes int
			if err := jobs.db.QueryRowContext(ctx, "SELECT length(pdf) FROM repository_volumes WHERE repository_id = ? AND number = 2", job.id).Scan(&inlineBytes); err != nil || inlineBytes != 0 {
				t.Fatalf("database contains inline PDF bytes: %d, %v", inlineBytes, err)
			}
			_, pdf, err := jobs.volumePDF(ctx, job.id, 2)
			if err != nil || string(pdf) != "download 2" {
				t.Fatalf("external download: %q %v", pdf, err)
			}
			_, cover, err := jobs.repositoryPrintFile(ctx, job.id, 2, true)
			if err != nil || string(cover) != "cover 2" {
				t.Fatalf("external cover: %q %v", cover, err)
			}
			jobs.checkout = &checkoutConfig{lulu: &luluConfig{s3Artifacts: true, packageID: paperbackPackage}}
			if !jobs.checkout.lulu.supports(saved) {
				t.Fatal("Lulu did not recognize the stored S3 print files")
			}
			files, err := jobs.luluGeneratedFileURLs(ctx, job.id, prefix, 2)
			if err != nil {
				t.Fatal(err)
			}
			for name, raw := range map[string]string{"interior": files.InteriorURL, "cover": files.CoverURL} {
				u, err := url.Parse(raw)
				if err != nil || u.Scheme != "https" || !strings.HasSuffix(u.Path, "/volume-2/"+name+".pdf") || u.Query().Get("X-Amz-Signature") == "" {
					t.Fatalf("invalid signed %s URL: %v", name, err)
				}
			}
			if _, err := jobs.db.ExecContext(ctx, `INSERT INTO print_orders
				(id, repository_id, amount_cents, lulu_status, lulu_package)
				VALUES (?, ?, 2450, 'awaiting_payment', ?)`, job.id, job.id, paperbackPackage); err != nil {
				t.Fatal(err)
			}
			address := luluAddress{Name: "Test", Street1: "55 Trinity Ave SW", City: "Atlanta",
				State: "GA", Country: "US", Postcode: "30303", Phone: "+14045550142", Email: "test@example.com"}
			if err := jobs.recordPayment(ctx, job.id, "cs_test_"+job.id, 2450, 0, 0, 2450, address); err != nil {
				t.Fatal(err)
			}
			fulfillment, err := jobs.claimFulfillment(ctx)
			if err != nil || fulfillment.orderID != job.id || fulfillment.snapshot != job.id {
				t.Fatalf("wrong fulfillment claim: %+v, %v", fulfillment, err)
			}
			if err := jobs.saveLuluJob(ctx, job.id, 123, "CREATED"); err != nil {
				t.Fatal(err)
			}

		})
	}
}
