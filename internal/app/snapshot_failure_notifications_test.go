package app

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"testing"

	snapshotpkg "sourcebound/internal/snapshot"
	storepkg "sourcebound/internal/store"
)

func TestDynamoSnapshotFailureNotification(t *testing.T) {
	endpoint := os.Getenv("SOURCEBOUND_TEST_DYNAMODB_ENDPOINT")
	if endpoint == "" {
		t.Skip("DynamoDB Local endpoint not configured")
	}
	t.Setenv("SOURCEBOUND_DYNAMODB_ENDPOINT", endpoint)
	t.Setenv("SOURCEBOUND_DYNAMODB_TABLE", "sourcebound-failure-notice-"+rand.Text())
	t.Setenv("SOURCEBOUND_WORKER_FAILURE_TOPIC", "arn:aws:sns:us-east-1:123456789012:render-failures")
	t.Setenv("SOURCEBOUND_PUBLIC_URL", "https://sourcebound.example")
	ctx := context.Background()
	store, err := storepkg.OpenDynamo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	jobs := &application{store: store}
	snapshot := storepkg.StoredRecord{ID: rand.Text(), Kind: "snapshot", Repository: "test/book", Status: "failed", Message: "Repository is too large"}
	if err := store.Put(ctx, &snapshot); err != nil {
		t.Fatal(err)
	}
	if work := storepkg.RecordWork(snapshot); work != "render-failed" {
		t.Fatalf("failed snapshot work is %q", work)
	}
	calls := 0
	transient := errors.New("SNS unavailable")
	publish := func(_ context.Context, _, subject, message string) error {
		calls++
		if subject != "Source Bound - PDF generation failed" ||
			!strings.Contains(message, snapshot.Message) ||
			!strings.Contains(message, "https://sourcebound.example"+snapshotpkg.SnapshotPageURL(snapshot.ID)) {
			t.Fatalf("unexpected notification: %q %q", subject, message)
		}
		if calls == 1 {
			return transient
		}
		return nil
	}
	if err := jobs.snapshots().NotifySnapshotFailure(ctx, snapshot.ID, publish); !errors.Is(err, transient) {
		t.Fatalf("expected delivery failure to be retried: %v", err)
	}
	for range 2 {
		if err := jobs.snapshots().NotifySnapshotFailure(ctx, snapshot.ID, publish); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := store.Get(ctx, "snapshot", snapshot.ID)
	if err != nil || calls != 2 || saved.FailureNotifiedAt == 0 || storepkg.RecordWork(saved) != "" {
		t.Fatalf("delivery was not recorded or was repeated: calls=%d, err=%v", calls, err)
	}
}
