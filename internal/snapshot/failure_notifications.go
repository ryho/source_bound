package snapshot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	storepkg "sourcebound/internal/store"
)

func (jobs *Service) NotifySnapshotFailure(ctx context.Context, id string, publish func(context.Context, string, string, string) error) error {
	topic := os.Getenv("SOURCEBOUND_WORKER_FAILURE_TOPIC")
	if topic == "" {
		return nil
	}
	snapshot, err := jobs.Store.Get(ctx, "snapshot", id)
	if errors.Is(err, storepkg.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if snapshot.Status != "failed" || snapshot.FailureNotifiedAt != 0 {
		return nil
	}

	// Stream records for the same item are processed in order. Replays check
	// the saved marker before publishing another message.
	origin := strings.TrimRight(os.Getenv("SOURCEBOUND_PUBLIC_URL"), "/")
	message := fmt.Sprintf("Source Bound could not generate PDFs.\n\nRepository: %s\nRun: %s\nReason: %s\n\nView run: %s%s",
		snapshot.Repository, snapshot.ID, snapshot.Message, origin, SnapshotPageURL(snapshot.ID))
	if err := publish(ctx, topic, "Source Bound - PDF generation failed", message); err != nil {
		return err
	}
	err = jobs.Store.Update(ctx, "snapshot", id, func(current *storepkg.StoredRecord) error {
		if current.Status != "failed" || current.Attempt != snapshot.Attempt || current.FailureNotifiedAt != 0 {
			return storepkg.ErrConflict
		}
		current.FailureNotifiedAt = time.Now().Unix()
		return nil
	})
	if errors.Is(err, storepkg.ErrNotFound) || errors.Is(err, storepkg.ErrConflict) {
		return nil
	}
	return err
}
