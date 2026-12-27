package fulfillment

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"

	apiv1 "sourcebound/api/v1"
	storepkg "sourcebound/internal/store"
)

const LuluWebhookPath = "/v1/lulu/webhook"

const LuluStatusTopic = "PRINT_JOB_STATUS_CHANGED"

func ValidLuluSignature(secret, signature string, body []byte) bool {
	if secret == "" {
		return false
	}
	// Verify the original bytes, including whitespace, before decoding JSON.
	got, err := hex.DecodeString(signature)
	if err != nil || len(got) != sha256.Size {
		got, err = base64.StdEncoding.DecodeString(signature)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return err == nil && hmac.Equal(got, mac.Sum(nil))
}

// Notifications can arrive out of order. Use them as a trigger to fetch the
// current job, never as authority to submit a book or clear a manual hold.
func (jobs *Service) RefreshLuluWebhook(ctx context.Context, event *apiv1.LuluEvent_Job) error {
	order, err := jobs.Store.Get(ctx, "order", event.ExternalId)
	if errors.Is(err, storepkg.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if order.Paid == 0 {
		return nil
	}
	if order.LuluStatus == "submitting" {
		// The webhook can race the original POST. Retry after its job ID is saved.
		return storepkg.ErrConflict
	}
	if storepkg.RecordWork(order) != "poll" || order.LuluID != event.Id || order.VendorStatus == event.GetStatus().GetName() {
		return nil
	}
	job, err := jobs.Lulu.LookupJob(ctx, order.ID, order.LuluID)
	if err != nil {
		return err
	}
	if job.Status.Name == order.VendorStatus && (job.PaidCostCents() == 0 || job.PaidCostCents() == order.LuluPaidCents) {
		return nil
	}
	return jobs.SaveLuluJob(ctx, order.ID, job, job.Status.Name, order.Version)
}
