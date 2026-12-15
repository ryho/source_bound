package main

import (
	"encoding/json"
	"google.golang.org/protobuf/encoding/protojson"
	"net/http"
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
	if canDistribute {
		data["printFileCount"] = job.printFileCount
		data["printPageCounts"] = job.printPages
	}
	available := job.status == "ready" && canDistribute && jobs.checkout != nil && (jobs.checkout.lulu == nil || jobs.checkout.lulu.supports(job))
	data["checkoutAvailable"] = available
	if available {
		data["pricingMode"] = "quote"
		data["quoteShipping"] = checkoutQuoteFieldsEnabled(jobs.checkout)
	}
	writeFrontendJSON(w, data)
}
func (jobs *repositoryJobs) orderViewHTTP(w http.ResponseWriter, r *http.Request) {
	record, err := jobs.store.get(r.Context(), "order", r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return
	}
	order := orderFromRecord(record)
	order.VendorCost = ""
	order.LuluJob = 0
	writeFrontendJSON(w, order)
}
func writeFrontendJSON(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	_ = json.NewEncoder(w).Encode(data)
}
