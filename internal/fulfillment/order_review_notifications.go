package fulfillment

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	awspkg "sourcebound/internal/aws"
	storepkg "sourcebound/internal/store"
)

func markOrderReview(r *storepkg.StoredRecord, reason string) {
	if r.LuluStatus != "needs_review" {
		r.ReviewNotifiedAt = 0
		r.ReviewClaimUntil = 0
	}
	r.LuluStatus = "needs_review"
	r.ReviewReason = reason
}

func (jobs *Service) NotifyOrderReview(ctx context.Context, id string) error {
	topic := os.Getenv("SOURCEBOUND_REVIEW_TOPIC")
	if topic == "" {
		return nil
	}
	var r storepkg.StoredRecord
	err := jobs.Store.Update(ctx, "order", id, func(current *storepkg.StoredRecord) error {
		if current.Paid == 0 || current.LuluStatus != "needs_review" || current.ReviewNotifiedAt != 0 || current.ReviewClaimUntil > time.Now().Unix() {
			return storepkg.ErrConflict
		}
		current.ReviewClaimUntil = time.Now().Add(time.Minute).Unix()
		r = *current
		return nil
	})
	if errors.Is(err, storepkg.ErrConflict) {
		return nil
	}
	if err != nil {
		return err
	}
	var reason = r.ReviewReason
	if reason == "" {
		reason = "The order requires fulfillment review."
	}
	message := fmt.Sprintf("A paid Source Bound order needs review.\n\nOrder: %s\nRepository: %s\nReason: %s\nPrinting: on hold\n\nReview orders: %s/admin/orders", r.ID, r.Repository, reason, strings.TrimRight(os.Getenv("SOURCEBOUND_PUBLIC_URL"), "/"))
	if err := awspkg.PublishNotification(ctx, topic, "Source Bound - Order needs review", message); err != nil {
		return err
	}
	err = jobs.Store.Update(ctx, "order", id, func(current *storepkg.StoredRecord) error {
		if current.LuluStatus != "needs_review" || current.ReviewNotifiedAt != 0 {
			return storepkg.ErrConflict
		}
		current.ReviewNotifiedAt = time.Now().Unix()
		current.ReviewClaimUntil = 0
		return nil
	})
	if errors.Is(err, storepkg.ErrConflict) {
		return nil
	}
	return err
}
