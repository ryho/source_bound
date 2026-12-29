package app

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	apiv1 "sourcebound/api/v1"
	storepkg "sourcebound/internal/store"
)

func (jobs *application) snapshotViewHTTP(w http.ResponseWriter, r *http.Request) {
	job, err := jobs.snapshots().Find(r.Context(), r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return
	}
	data := &apiv1.SnapshotView{ShowAdminLink: jobs.showAdminLink(r), Job: jobs.distributionMessage(job), Repository: job.Repository}
	data.RepositoryDescription = jobs.snapshotDescription(r.Context(), job)
	canDistribute := job.CanDistribute(jobs.enforceLicense)
	data.LicenseReviewRequired = job.Status == "ready" && !canDistribute
	data.ApprovalEmailAvailable = data.LicenseReviewRequired && job.PrintFileCount > 0 && approvalSender() != ""

	if canDistribute && job.Status == "ready" {
		if job.PrintFileCount > 0 && job.CanDistribute(true) {
			selection, err := jobs.featuredSettings(r.Context())
			if err != nil {
				writeJobError(w, err)
				return
			}
			data.Featured = slices.Contains(selection.FeaturedIDs, job.Id)
		}
		data.CoverPreview = job.FrontCover()
		data.PrintFileCount = int32(job.PrintFileCount)
		data.PrintPageCounts = int32List(job.PrintPages)
	}
	available := job.Status == "ready" && canDistribute && jobs.checkout != nil && (jobs.checkout.Lulu == nil || jobs.checkout.Lulu.Supports(job))
	data.CheckoutAvailable = available
	if available {
		data.Sandbox = !jobs.checkout.Live
		data.PricingMode = "quote"
		data.QuoteShipping = checkoutQuoteFieldsEnabled(jobs.checkout)
	}
	writeFrontendJSON(w, data)
}

func validOrderCredential(value string) bool {
	return len(value) == 26 && strings.Trim(value, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") == ""
}

func (jobs *application) orderViewHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	id := r.PathValue("id")
	if !ok || !validOrderCredential(id) || !validOrderCredential(token) {
		writeAPIError(w, http.StatusNotFound, "Order not found.")
		return
	}
	record, err := jobs.store.Get(r.Context(), "order", id)
	if err != nil && !errors.Is(err, storepkg.ErrNotFound) {
		writeJobError(w, err)
		return
	}
	if err != nil || subtle.ConstantTimeCompare([]byte(token), []byte(record.OrderViewToken)) != 1 {
		writeAPIError(w, http.StatusNotFound, "Order not found.")
		return
	}
	order := orderFromRecord(record)
	created := ""
	if record.Created > 0 {
		created = time.Unix(record.Created, 0).UTC().Format(time.RFC3339)
	}
	var shipments []*apiv1.Shipment
	if order.Paid && record.VendorStatus == "SHIPPED" {
		for _, shipment := range record.Shipments {
			shipments = append(shipments, &apiv1.Shipment{Carrier: shipment.Carrier, TrackingNumber: shipment.TrackingNumber, TrackingUrls: shipment.TrackingURLs})
		}
	}
	writeFrontendJSON(w, &apiv1.OrderView{
		Shipments:    shipments,
		LocalPayment: record.LocalPayment(),
		ShippingName: record.ShippingName, CreatedAt: created,
		Id: order.ID, Snapshot: order.Snapshot, Repository: order.Repository, Status: order.Status,
		Subtotal: order.Subtotal, Shipping: order.Shipping, Tax: order.Tax, Total: order.Total,
		Volumes: int32List(order.Volumes), Copies: int32(order.Copies), PrintOption: order.PrintOption, Refresh: order.Refresh,
	})
}

func int32List(values []int) []int32 {
	result := make([]int32, len(values))
	for i, v := range values {
		result[i] = int32(v)
	}
	return result
}

func writeFrontendJSON(w http.ResponseWriter, data proto.Message) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	writeJSONMessage(w, http.StatusOK, data, protojson.MarshalOptions{EmitDefaultValues: true})
}
