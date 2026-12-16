package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

func (jobs *repositoryJobs) notifySnapshotFailure(ctx context.Context, id string, publish func(context.Context, string, string, string) error) error {
	topic := os.Getenv("SOURCEBOUND_WORKER_FAILURE_TOPIC")
	if topic == "" {
		return nil
	}
	snapshot, err := jobs.store.get(ctx, "snapshot", id)
	if errors.Is(err, errNotFound) {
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
		snapshot.Repository, snapshot.ID, snapshot.Message, origin, snapshotPageURL(snapshot.ID))
	if err := publish(ctx, topic, "Source Bound - PDF generation failed", message); err != nil {
		return err
	}
	err = jobs.store.update(ctx, "snapshot", id, func(current *storedRecord) error {
		if current.Status != "failed" || current.Attempt != snapshot.Attempt || current.FailureNotifiedAt != 0 {
			return errConflict
		}
		current.FailureNotifiedAt = time.Now().Unix()
		return nil
	})
	if errors.Is(err, errNotFound) || errors.Is(err, errConflict) {
		return nil
	}
	return err
}
