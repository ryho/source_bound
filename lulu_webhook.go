package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"
)

const luluWebhookPath = "/v1/lulu/webhook"
const luluStatusTopic = "PRINT_JOB_STATUS_CHANGED"

func validLuluSignature(secret, signature string, body []byte) bool {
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

func (jobs *repositoryJobs) luluWebhookHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		} else {
			w.WriteHeader(http.StatusBadRequest)
		}
		return
	}
	if !validLuluSignature(jobs.checkout.lulu.secret, r.Header.Get("Lulu-HMAC-SHA256"), body) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var event struct {
		Topic string        `json:"topic"`
		Data  luluJobStatus `json:"data"`
	}
	if err := json.Unmarshal(body, &event); err != nil || event.Topic == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// Lulu's test events and jobs for other applications share the subscription.
	if event.Topic == luluStatusTopic && validOrderCredential(event.Data.ExternalID) && event.Data.ID > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		if err := jobs.refreshLuluWebhook(ctx, event.Data); err != nil {
			log.Printf("Lulu webhook for job %d could not be reconciled: %v", event.Data.ID, err)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}

// Notifications can arrive out of order. Use them as a trigger to fetch the
// current job, never as authority to submit a book or clear a manual hold.
func (jobs *repositoryJobs) refreshLuluWebhook(ctx context.Context, event luluJobStatus) error {
	order, err := jobs.store.get(ctx, "order", event.ExternalID)
	if errors.Is(err, errNotFound) {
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
		return errConflict
	}
	if recordWork(order) != "poll" || order.LuluID != event.ID || order.VendorStatus == event.Status.Name {
		return nil
	}
	job, err := jobs.checkout.lulu.lookupJob(ctx, order.ID, order.LuluID)
	if err != nil {
		return err
	}
	if job.Status.Name == order.VendorStatus && (job.paidCostCents() == 0 || job.paidCostCents() == order.LuluPaidCents) {
		return nil
	}
	return jobs.saveLuluJob(ctx, order.ID, job, job.Status.Name, order.Version)
}
