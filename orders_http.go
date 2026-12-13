package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	_ "embed"
	"encoding/json"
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
	ID, Snapshot, Repository, Status, VendorStatus string
	Subtotal, Shipping, Tax, Total, VendorCost     string
	Volumes                                        []int
	LuluJob                                        int64
	Paid, Refresh, Review                          bool
}

func orderPath(id string) string {
	return "/orders/" + id
}

func money(cents int64) string {
	return fmt.Sprintf("$%d.%02d", cents/100, cents%100)
}

const orderViewSelect = `
	SELECT o.id, o.repository_id, r.repository, o.volumes, o.amount_cents, o.shipping_cents,
		o.tax_cents, o.total_cents, o.quote_cost_cents, o.paid_at, o.lulu_status, o.lulu_job_id, o.lulu_vendor_status
	FROM print_orders o JOIN repository_jobs r ON r.id = o.repository_id`

func scanOrderView(row interface{ Scan(...any) error }) (orderView, error) {
	var order orderView
	var selection string
	var subtotal, shipping int64
	var tax, total, cost, paid, jobID sql.NullInt64
	var status sql.NullString
	err := row.Scan(&order.ID, &order.Snapshot, &order.Repository, &selection, &subtotal, &shipping,
		&tax, &total, &cost, &paid, &status, &jobID, &order.VendorStatus)
	if err != nil {
		return order, err
	}
	if err := json.Unmarshal([]byte(selection), &order.Volumes); err != nil {
		return order, err
	}
	order.Subtotal, order.Shipping = money(subtotal), money(shipping)
	order.Paid, order.LuluJob = paid.Valid, jobID.Int64
	if tax.Valid {
		order.Tax = money(tax.Int64)
	}
	if total.Valid {
		order.Total = money(total.Int64)
	}
	if cost.Valid {
		order.VendorCost = money(cost.Int64)
	}
	order.Review = status.String == "needs_review"
	switch {
	case !order.Paid:
		order.Status, order.Refresh = "Waiting for payment", true
	case order.Review:
		order.Status = "Payment received · fulfillment needs review"
	case order.VendorStatus == "REJECTED" || order.VendorStatus == "CANCELED":
		order.Status = "Payment received · fulfillment needs review"
	case order.VendorStatus == "SHIPPED":
		order.Status = "Shipped"
	case status.String == "submitted":
		order.Status, order.Refresh = "Submitted to Lulu", true
	case status.String == "submitting":
		order.Status, order.Refresh = "Submitting to Lulu", true
	case status.String == "awaiting_payment":
		order.Status, order.Refresh = "Queued for fulfillment", true
	default:
		order.Status = "Payment received"
	}
	return order, nil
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

func (jobs *repositoryJobs) orderHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if len(id) != 26 || strings.Trim(id, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" {
		http.NotFound(w, r)
		return
	}
	order, err := scanOrderView(jobs.db.QueryRowContext(r.Context(), orderViewSelect+` WHERE o.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeOrdersPage(w, "order", order)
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
	rows, err := jobs.db.QueryContext(r.Context(), orderViewSelect+`
		WHERE o.paid_at IS NOT NULL
		ORDER BY (COALESCE(o.lulu_status = 'needs_review', FALSE) OR o.lulu_vendor_status IN ('REJECTED', 'CANCELED')) DESC,
		         o.paid_at DESC, o.id DESC LIMIT 100`)
	if err != nil {
		writeJobError(w, err)
		return
	}
	defer rows.Close()
	data := struct {
		Orders    []orderView
		Reconcile bool
	}{Reconcile: jobs.checkout != nil && jobs.checkout.lulu != nil}
	for rows.Next() {
		order, err := scanOrderView(rows)
		if err != nil {
			writeJobError(w, err)
			return
		}
		data.Orders = append(data.Orders, order)
	}
	if err := rows.Err(); err != nil {
		writeJobError(w, err)
		return
	}
	writeOrdersPage(w, "admin", data)
}

func (jobs *repositoryJobs) reconcileOrderHTTP(w http.ResponseWriter, r *http.Request) {
	if jobs.checkout == nil || jobs.checkout.lulu == nil {
		http.Error(w, "Lulu is unavailable.", http.StatusServiceUnavailable)
		return
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" || r.Header.Get("Origin") != jobs.checkout.origin {
		http.Error(w, "Reconcile from the orders page.", http.StatusForbidden)
		return
	}
	id := r.PathValue("id")
	var jobID sql.NullInt64
	err := jobs.db.QueryRowContext(r.Context(), `
		SELECT lulu_job_id FROM print_orders WHERE id = ? AND paid_at IS NOT NULL
		AND lulu_status IN ('needs_review', 'submitted')`, id).Scan(&jobID)
	if err != nil {
		writeJobError(w, err)
		return
	}
	// Reconciliation only reads Lulu, even when the original submission timed out.
	job, err := jobs.checkout.lulu.lookupJob(r.Context(), id, jobID.Int64)
	if err != nil {
		log.Printf("reconcile Lulu order %s: %v", id, err)
		http.Error(w, "Could not confirm a matching Lulu job. The order was left for review.", http.StatusConflict)
		return
	}
	ctx := r.Context()
	if err := jobs.saveLuluJob(ctx, id, job.ID, job.Status.Name); err != nil {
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
