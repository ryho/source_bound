package app

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	bookpkg "sourcebound/internal/book"
	checkoutpkg "sourcebound/internal/checkout"
	coverpkg "sourcebound/internal/cover"
	editionpkg "sourcebound/internal/edition"
	fulfillmentpkg "sourcebound/internal/fulfillment"
	licensepkg "sourcebound/internal/license"
	printingpkg "sourcebound/internal/printing"
	snapshotpkg "sourcebound/internal/snapshot"
	sourcepkg "sourcebound/internal/source"
	storepkg "sourcebound/internal/store"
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
	store, err := storepkg.OpenDynamo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	jobs := &application{store: store, artifacts: &storepkg.LocalArtifacts{Dir: t.TempDir()}}
	job, err := jobs.snapshots().Create(ctx, sourcepkg.RepositoryEdition{Repository: "test/" + rand.Text()}, editionpkg.EditionOptions{Mode: editionpkg.FullEdition})
	if err != nil {
		t.Fatal(err)
	}
	r, err := store.Get(ctx, "snapshot", job.Id)
	if err != nil {
		t.Fatal(err)
	}
	stale := r
	r.Status = "running"
	r.Attempt = 1
	if err = store.Put(ctx, &r); err != nil {
		t.Fatal(err)
	}
	if err = store.Put(ctx, &stale); !errors.Is(err, storepkg.ErrConflict) {
		t.Fatalf("stale write accepted: %v", err)
	}
	volumes := []bookpkg.RepositoryVolume{{PrintPages: 32, PrintInterior: []byte("interior"), PrintCover: []byte("cover")}, {PrintPages: 32, PrintInterior: []byte("second")}}
	prefix := "tests/" + job.Id
	if err = jobs.snapshots().UploadArtifacts(ctx, prefix, volumes); err != nil {
		t.Fatal(err)
	}
	if err = jobs.snapshots().SaveRepositoryVolumes(ctx, snapshotpkg.Claim{Id: job.Id, Attempt: 1}, volumes, "ready", "", 2, 0, sourcepkg.RepositoryEdition{}, "", "[]", prefix, licensepkg.LicenseAssessment{}); err != nil {
		t.Fatal(err)
	}
	saved, err := jobs.snapshots().Find(ctx, job.Id)
	if err != nil || len(saved.VolumePages) != 2 {
		t.Fatalf("snapshot: %+v %v", saved, err)
	}
	_, b, err := jobs.snapshots().RepositoryPrintFile(ctx, job.Id, 2, false)
	if err != nil || string(b) != "second" {
		t.Fatalf("artifact: %q %v", b, err)
	}
	id := rand.Text()
	order := storepkg.StoredRecord{ID: id, Kind: "order", Snapshot: job.Id, Amount: 100, Shipping: 20, Created: time.Now().Unix(), LuluStatus: "awaiting_payment", Package: coverpkg.PaperbackPackage, Session: "session"}
	if err = store.Put(ctx, &order); err != nil {
		t.Fatal(err)
	}
	if err = jobs.fulfillment().RecordPayment(ctx, id, "wrong-session", 100, 20, 3, 123, printingpkg.LuluAddress{}); err != nil {
		t.Fatal(err)
	}
	rejected, err := store.Get(ctx, "order", id)
	if err != nil || rejected.Paid != 0 {
		t.Fatalf("mismatched payment changed order: %+v %v", rejected, err)
	}
	address := printingpkg.LuluAddress{Name: "Test", Phone: "1234567890", Email: "test@example.com", Street1: "1 Test St", City: "Boston", State: "MA", Postcode: "02101", Country: "US"}
	var wg sync.WaitGroup
	var failures atomic.Int64
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := jobs.fulfillment().RecordPayment(ctx, id, "session", 100, 20, 3, 123, address); err != nil {
				failures.Add(1)
			}
		}()
	}
	wg.Wait()
	if failures.Load() != 0 {
		t.Fatal("concurrent payment failed")
	}
	paid, err := store.Get(ctx, "order", id)
	if err != nil || paid.Paid == 0 || paid.Total != 123 || !paid.Address.Complete() {
		t.Fatalf("payment %+v %v", paid, err)
	}
	jobs.checkout = &checkoutpkg.CheckoutConfig{Lulu: &fulfillmentpkg.LuluConfig{ArtifactOrigin: "https://example.com"}}
	claim, err := jobs.fulfillment().ClaimFulfillment(ctx)
	if err != nil || claim.OrderID != id {
		t.Fatalf("claim %+v %v", claim, err)
	}
	if err = store.Update(ctx, "order", id, func(r *storepkg.StoredRecord) error { r.ClaimUntil = 1; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err = jobs.fulfillment().ClaimFulfillment(ctx); err != nil {
		t.Fatal(err)
	}
	held, _ := store.Get(ctx, "order", id)
	if held.LuluStatus != "needs_review" {
		t.Fatal("expired sender was not held for review")
	}
}
