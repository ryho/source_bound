package app

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	apiv1 "sourcebound/api/v1"
	checkoutpkg "sourcebound/internal/checkout"
	fulfillmentpkg "sourcebound/internal/fulfillment"
	storepkg "sourcebound/internal/store"
	"sourcebound/web"
)

var ordersTemplate = template.Must(template.New("orders").Parse(web.OrdersHTML))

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

func orderFromRecord(r storepkg.StoredRecord) orderView {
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
	case r.LuluStatus == "submitted" && r.VendorStatus == "IN_PRODUCTION":
		o.Status = "In production"
		o.Refresh = true
	case r.LuluStatus == "submitted" && r.VendorStatus == "PRODUCTION_DELAYED":
		o.Status = "Production delayed"
		o.Refresh = true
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

func (jobs *application) isAdmin(r *http.Request) bool {
	user, password, ok := r.BasicAuth()
	expected := sha256.Sum256([]byte(jobs.adminPassword))
	actual := sha256.Sum256([]byte(password))
	return jobs.adminPassword != "" && ok && user == "admin" && subtle.ConstantTimeCompare(actual[:], expected[:]) == 1
}

const adminHintCookie = "sourcebound_admin_hint"

func (jobs *application) setAdminHint(w http.ResponseWriter, r *http.Request) {
	const lifetime = 30 * time.Minute
	expiry := strconv.FormatInt(time.Now().Add(lifetime).Unix(), 10)
	http.SetCookie(w, &http.Cookie{
		Name: adminHintCookie, Value: expiry + "." + jobs.adminReviewToken("snapshot-link:"+expiry),
		Path: "/v1/snapshots/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: r.TLS != nil || r.Header.Get("CloudFront-Forwarded-Proto") == "https" || r.Header.Get("X-Forwarded-Proto") == "https",
		MaxAge: int(lifetime.Seconds()),
	})
}

func (jobs *application) showAdminLink(r *http.Request) bool {
	if jobs.isAdmin(r) {
		return true
	}
	if jobs.adminPassword == "" {
		return false
	}
	cookie, err := r.Cookie(adminHintCookie)
	if err != nil {
		return false
	}
	expiry, signature, ok := strings.Cut(cookie.Value, ".")
	until, err := strconv.ParseInt(expiry, 10, 64)
	return ok && err == nil && until > time.Now().Unix() && subtle.ConstantTimeCompare([]byte(signature), []byte(jobs.adminReviewToken("snapshot-link:"+expiry))) == 1
}

func (jobs *application) orderAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !jobs.isAdmin(r) {
			w.Header().Set("WWW-Authenticate", `Basic realm="SourceBound fulfillment", charset="UTF-8"`)
			http.Error(w, "Sign in to view fulfillment orders.", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet {
			jobs.setAdminHint(w, r)
		}
		next(w, r)
	}
}

func (jobs *application) orderAdminHTTP(w http.ResponseWriter, r *http.Request) {
	rows, err := jobs.store.List(r.Context(), "order")
	if err != nil {
		writeJobError(w, err)
		return
	}
	data := struct {
		Orders       []orderView
		Reconcile    bool
		Webhook      fulfillmentpkg.WebhookView
		WebhookToken string
	}{Reconcile: jobs.checkout != nil && jobs.checkout.Lulu != nil}
	if data.Reconcile && strings.HasPrefix(jobs.checkout.Origin, "https://") {
		data.Webhook = jobs.checkout.Lulu.WebhookView(r.Context(), jobs.checkout.Origin+fulfillmentpkg.LuluWebhookPath)
		data.WebhookToken = jobs.adminReviewToken(fulfillmentpkg.LuluSubscriptionPath)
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

func (jobs *application) reconcileOrderHTTP(w http.ResponseWriter, r *http.Request) {
	if jobs.checkout == nil || jobs.checkout.Lulu == nil {
		http.Error(w, "Lulu is unavailable.", http.StatusServiceUnavailable)
		return
	}
	form := &apiv1.ReviewRequest{}
	if !jobs.parseAdminReviewForm(w, r, r.URL.Path, form) {
		return
	}
	id := r.PathValue("id")
	record, err := jobs.store.Get(r.Context(), "order", id)
	if err != nil {
		writeJobError(w, err)
		return
	}
	if record.Paid == 0 || (record.LuluStatus != "needs_review" && record.LuluStatus != "submitted") {
		http.Error(w, "Order is unavailable for reconciliation.", 409)
		return
	}
	job, err := jobs.checkout.Lulu.LookupJob(r.Context(), id, record.LuluID)
	if err != nil {
		log.Printf("reconcile Lulu order %s: %v", id, err)
		http.Error(w, "Could not confirm a matching Lulu job. The order was left for review.", http.StatusConflict)
		return
	}
	ctx := r.Context()
	if err := jobs.fulfillment().SaveLuluJob(ctx, id, job, job.Status.Name, record.Version); err != nil {
		if errors.Is(err, storepkg.ErrConflict) {
			http.Error(w, "This order changed during reconciliation. Reload the order list and try again.", http.StatusConflict)
			return
		}
		writeJobError(w, err)
		return
	}
	http.Redirect(w, r, "/admin/orders", http.StatusSeeOther)
}

func checkoutQuoteFieldsEnabled(c *checkoutpkg.CheckoutConfig) bool {
	return c != nil && c.Lulu != nil && c.Lulu.GeneratedFiles()
}

func adminPasswordValid(password string) bool {
	return len(password) >= 20
}
