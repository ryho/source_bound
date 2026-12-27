package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"

	apiv1 "sourcebound/api/v1"
	fulfillmentpkg "sourcebound/internal/fulfillment"
)

func (jobs *application) luluWebhookHTTP(w http.ResponseWriter, r *http.Request) {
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
	if !fulfillmentpkg.ValidLuluSignature(jobs.checkout.Lulu.Secret, r.Header.Get("Lulu-HMAC-SHA256"), body) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var event apiv1.LuluEvent
	if err := json.Unmarshal(body, &event); err != nil || event.Topic == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// Lulu's test events and jobs for other applications share the subscription.
	if event.Topic == fulfillmentpkg.LuluStatusTopic && validOrderCredential(event.GetData().GetExternalId()) && event.Data.Id > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		if err := jobs.fulfillment().RefreshLuluWebhook(ctx, event.Data); err != nil {
			log.Printf("Lulu webhook for job %d could not be reconciled: %v", event.Data.Id, err)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}
