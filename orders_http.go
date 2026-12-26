package main

import (
	"crypto/sha256"
	"crypto/subtle"

	_ "embed"
	"errors"

	"fmt"
	"html/template"
	"log"
	"net/http"
	"strings"
)

//go:embed web/orders.html
var ordersHTML string

var ordersTemplate = template.Must(template.New("orders").Parse(ordersHTML))

type orderView struct {
	ReconcileToken                                               string `json:"-"`
	ID, Snapshot, Repository, Status, VendorStatus, ReviewReason string
	StatusTone, StatusIcon                                       string
	Subtotal, Shipping, Tax, Total, VendorCost, LuluPaid         string
	Volumes                                                      []int
	Copies                                                       int
	PrintOption                                                  string
	LuluJob                                                      int64
	Paid, Refresh, Review                                        bool
}

func money(cents int64) string {
	return fmt.Sprintf("$%d.%02d", cents/100, cents%100)
}

func orderFromRecord(r storedRecord) orderView {
	o := orderView{ID: r.ID, Snapshot: r.Snapshot, Repository: r.Repository, Volumes: r.Volumes, Subtotal: money(r.Amount), Shipping: money(r.Shipping), LuluJob: r.LuluID, VendorStatus: r.VendorStatus, Paid: r.Paid > 0, Review: r.LuluStatus == "needs_review"}
	o.Copies = max(1, r.Copies)
	if o.Review {
		o.ReviewReason = r.ReviewReason
	}
	o.PrintOption = r.PrintOption
	if o.Paid {
		o.Tax = money(r.Tax)
		o.Total = money(r.Total)
	}
	if r.LuluPaidCents > 0 {
		o.LuluPaid = money(r.LuluPaidCents)
	}
	if r.Destination != "" {
		o.VendorCost = money(r.Cost)
	}
	switch {
	case !o.Paid:
		o.Status = "Waiting for payment"
		o.Refresh = true
	case o.Review || r.VendorStatus == "REJECTED" || r.VendorStatus == "CANCELED":
		o.Status = "Payment received · fulfillment needs review"
	case r.VendorStatus == "SHIPPED":
		o.Status = "Shipped"
	case r.LuluStatus == "submitted":
		o.Status = "Submitted to Lulu"
		o.Refresh = true
	case r.LuluStatus == "submitting":
		o.Status = "Submitting to Lulu"
		o.Refresh = true
	case r.LuluStatus == "awaiting_payment":
		o.Status = "Queued for fulfillment"
		o.Refresh = true
	default:
		o.Status = "Payment received"
	}
	switch {
	case o.Review || r.VendorStatus == "REJECTED" || r.VendorStatus == "CANCELED":
		o.StatusTone, o.StatusIcon = "required", "✕"
	case r.VendorStatus == "SHIPPED":
		o.StatusTone, o.StatusIcon = "approved", "✓"
	default:
		o.StatusTone, o.StatusIcon = "progress", "◷"
	}
	return o
}
func writeOrdersPage(w http.ResponseWriter, templateName string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	if err := ordersTemplate.ExecuteTemplate(w, templateName, data); err != nil {
		log.Printf("render orders page: %v", err)
	}
}

func (jobs *repositoryJobs) orderAdmin(next http.HandlerFunc) http.HandlerFunc {
	expected := sha256.Sum256([]byte(jobs.adminPassword))
	return func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		actual := sha256.Sum256([]byte(password))
		w.Header().Set("Cache-Control", "no-store")
		if !ok || user != "admin" || subtle.ConstantTimeCompare(actual[:], expected[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="SourceBound fulfillment", charset="UTF-8"`)
			http.Error(w, "Sign in to view fulfillment orders.", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func (jobs *repositoryJobs) orderAdminHTTP(w http.ResponseWriter, r *http.Request) {
	rows, err := jobs.store.list(r.Context(), "order")
	if err != nil {
		writeJobError(w, err)
		return
	}
	data := struct {
		Orders       []orderView
		Reconcile    bool
		Webhook      webhookView
		WebhookToken string
	}{Reconcile: jobs.checkout != nil && jobs.checkout.lulu != nil}
	if data.Reconcile && strings.HasPrefix(jobs.checkout.origin, "https://") {
		data.Webhook = jobs.checkout.lulu.webhookView(r.Context(), jobs.checkout.origin+luluWebhookPath)
		data.WebhookToken = jobs.adminReviewToken(luluSubscriptionPath)
	}
	for i := len(rows) - 1; i >= 0 && len(data.Orders) < 100; i-- {
		if rows[i].Paid > 0 {
			order := orderFromRecord(rows[i])
			if data.Reconcile && (order.Review || (order.LuluJob > 0 && order.LuluPaid == "")) {
				order.ReconcileToken = jobs.adminReviewToken("/admin/orders/" + order.ID + "/reconcile")
			}
			data.Orders = append(data.Orders, order)
		}
	}
	writeOrdersPage(w, "admin", data)
}

func (jobs *repositoryJobs) reconcileOrderHTTP(w http.ResponseWriter, r *http.Request) {
	if jobs.checkout == nil || jobs.checkout.lulu == nil {
		http.Error(w, "Lulu is unavailable.", http.StatusServiceUnavailable)
		return
	}
	if !jobs.parseAdminReviewForm(w, r, r.URL.Path) {
		return
	}
	id := r.PathValue("id")
	record, err := jobs.store.get(r.Context(), "order", id)
	if err != nil {
		writeJobError(w, err)
		return
	}
	if record.Paid == 0 || (record.LuluStatus != "needs_review" && record.LuluStatus != "submitted") {
		http.Error(w, "Order is unavailable for reconciliation.", 409)
		return
	}
	job, err := jobs.checkout.lulu.lookupJob(r.Context(), id, record.LuluID)
	if err != nil {
		log.Printf("reconcile Lulu order %s: %v", id, err)
		http.Error(w, "Could not confirm a matching Lulu job. The order was left for review.", http.StatusConflict)
		return
	}
	ctx := r.Context()
	if err := jobs.saveLuluJob(ctx, id, job, job.Status.Name, record.Version); err != nil {
		if errors.Is(err, errConflict) {
			http.Error(w, "This order changed during reconciliation. Reload the order list and try again.", http.StatusConflict)
			return
		}
		writeJobError(w, err)
		return
	}
	http.Redirect(w, r, "/admin/orders", http.StatusSeeOther)
}

func checkoutQuoteFieldsEnabled(c *checkoutConfig) bool {
	return c != nil && c.lulu != nil && c.lulu.generatedFiles()
}

func adminPasswordValid(password string) bool {
	return len(password) >= 20
}
