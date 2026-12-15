package main

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Run with SOURCEBOUND_TEST_DYNAMODB_ENDPOINT=http://127.0.0.1:8000.
func TestDynamoLifecycleAndConcurrency(t *testing.T) {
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
	jobs := &repositoryJobs{store: store, artifacts: &localArtifacts{dir: t.TempDir()}}
	job, err := jobs.create(ctx, repositoryEdition{repository: "test/" + rand.Text()}, editionOptions{Mode: fullEdition})
	if err != nil {
		t.Fatal(err)
	}
	r, err := store.get(ctx, "snapshot", job.id)
	if err != nil {
		t.Fatal(err)
	}
	stale := r
	r.Status = "running"
	r.Attempt = 1
	if err = store.put(ctx, &r); err != nil {
		t.Fatal(err)
	}
	if err = store.put(ctx, &stale); !errors.Is(err, errConflict) {
		t.Fatalf("stale write accepted: %v", err)
	}
	volumes := []repositoryVolume{{printPages: 32, printInterior: []byte("interior"), printCover: []byte("cover")}, {printPages: 32, printInterior: []byte("second")}}
	prefix := "tests/" + job.id
	if err = jobs.uploadArtifacts(ctx, prefix, volumes); err != nil {
		t.Fatal(err)
	}
	if err = jobs.saveRepositoryVolumes(ctx, repositoryClaim{id: job.id, attempt: 1}, volumes, "ready", "", 2, 0, repositoryEdition{}, "", "[]", prefix, licenseAssessment{}); err != nil {
		t.Fatal(err)
	}
	saved, err := jobs.find(ctx, job.id)
	if err != nil || len(saved.volumePages) != 2 {
		t.Fatalf("snapshot: %+v %v", saved, err)
	}
	_, b, err := jobs.repositoryPrintFile(ctx, job.id, 2, false)
	if err != nil || string(b) != "second" {
		t.Fatalf("artifact: %q %v", b, err)
	}
	id := rand.Text()
	order := storedRecord{ID: id, Kind: "order", Snapshot: job.id, Amount: 100, Shipping: 20, Created: time.Now().Unix(), LuluStatus: "awaiting_payment", Package: paperbackPackage, Session: "session"}
	if err = store.put(ctx, &order); err != nil {
		t.Fatal(err)
	}
	if err = jobs.recordPayment(ctx, id, "wrong-session", 100, 20, 3, 123, luluAddress{}); err != nil {
		t.Fatal(err)
	}
	rejected, err := store.get(ctx, "order", id)
	if err != nil || rejected.Paid != 0 {
		t.Fatalf("mismatched payment changed order: %+v %v", rejected, err)
	}
	address := luluAddress{Name: "Test", Phone: "1234567890", Email: "test@example.com", Street1: "1 Test St", City: "Boston", State: "MA", Postcode: "02101", Country: "US"}
	var wg sync.WaitGroup
	var failures atomic.Int64
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := jobs.recordPayment(ctx, id, "session", 100, 20, 3, 123, address); err != nil {
				failures.Add(1)
			}
		}()
	}
	wg.Wait()
	if failures.Load() != 0 {
		t.Fatal("concurrent payment failed")
	}
	paid, err := store.get(ctx, "order", id)
	if err != nil || paid.Paid == 0 || paid.Total != 123 || !paid.Address.complete() {
		t.Fatalf("payment %+v %v", paid, err)
	}
	jobs.checkout = &checkoutConfig{lulu: &luluConfig{artifactOrigin: "https://example.com"}}
	claim, err := jobs.claimFulfillment(ctx)
	if err != nil || claim.orderID != id {
		t.Fatalf("claim %+v %v", claim, err)
	}
	if err = store.update(ctx, "order", id, func(r *storedRecord) error { r.ClaimUntil = 1; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err = jobs.claimFulfillment(ctx); err != nil {
		t.Fatal(err)
	}
	held, _ := store.get(ctx, "order", id)
	if held.LuluStatus != "needs_review" {
		t.Fatal("expired sender was not held for review")
	}
}
