package app

import (
	"log"
	"net/http"
	"strings"

	apiv1 "sourcebound/api/v1"
	fulfillmentpkg "sourcebound/internal/fulfillment"
)

func (jobs *application) subscribeLuluHTTP(w http.ResponseWriter, r *http.Request) {
	form := &apiv1.ReviewRequest{}
	if !jobs.parseAdminReviewForm(w, r, fulfillmentpkg.LuluSubscriptionPath, form) {
		return
	}
	c := jobs.checkout
	if c == nil || c.Lulu == nil || !strings.HasPrefix(c.Origin, "https://") {
		http.Error(w, "Lulu requires a public HTTPS site with checkout enabled.", http.StatusServiceUnavailable)
		return
	}
	if err := c.Lulu.EnsureSubscription(r.Context(), c.Origin+fulfillmentpkg.LuluWebhookPath); err != nil {
		log.Printf("Lulu webhook setup: %v", err)
		http.Error(w, "Could not confirm the Lulu webhook. "+err.Error(), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/admin/orders", http.StatusSeeOther)
}
