package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"google.golang.org/protobuf/encoding/protojson"
	"net/http"
	"strings"
)

func (jobs *repositoryJobs) snapshotViewHTTP(w http.ResponseWriter, r *http.Request) {
	job, err := jobs.find(r.Context(), r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return
	}
	raw, err := protojson.Marshal(jobs.distributionMessage(job))
	if err != nil {
		writeJobError(w, err)
		return
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		writeJobError(w, err)
		return
	}
	data["repository"] = job.repository
	canDistribute := job.canDistribute(jobs.enforceLicense)
	data["licenseReviewRequired"] = job.status == "ready" && !canDistribute
	data["printFileCount"] = 0
	if canDistribute && job.status == "ready" {
		data["coverPreview"] = job.frontCover()
		data["printFileCount"] = job.printFileCount
		data["printPageCounts"] = job.printPages
	}
	available := job.status == "ready" && canDistribute && jobs.checkout != nil && (jobs.checkout.lulu == nil || jobs.checkout.lulu.supports(job))
	data["checkoutAvailable"] = available
	if available {
		data["sandbox"] = !jobs.checkout.live
		data["pricingMode"] = "quote"
		data["quoteShipping"] = checkoutQuoteFieldsEnabled(jobs.checkout)
	}
	writeFrontendJSON(w, data)
}
func validOrderCredential(value string) bool {
	return len(value) == 26 && strings.Trim(value, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") == ""
}

func (jobs *repositoryJobs) orderViewHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	id := r.PathValue("id")
	if !ok || !validOrderCredential(id) || !validOrderCredential(token) {
		writeAPIError(w, http.StatusNotFound, "Order not found.")
		return
	}
	record, err := jobs.store.get(r.Context(), "order", id)
	if err != nil && !errors.Is(err, errNotFound) {
		writeJobError(w, err)
		return
	}
	if err != nil || subtle.ConstantTimeCompare([]byte(token), []byte(record.OrderViewToken)) != 1 {
		writeAPIError(w, http.StatusNotFound, "Order not found.")
		return
	}
	order := orderFromRecord(record)
	writeFrontendJSON(w, struct {
		ID, Snapshot, Repository, Status string
		Subtotal, Shipping, Tax, Total   string
		Volumes                          []int
		Copies                           int
		PrintOption                      string
		Refresh                          bool
	}{order.ID, order.Snapshot, order.Repository, order.Status, order.Subtotal, order.Shipping,
		order.Tax, order.Total, order.Volumes, order.Copies, order.PrintOption, order.Refresh})
}
func writeFrontendJSON(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	_ = json.NewEncoder(w).Encode(data)
}
