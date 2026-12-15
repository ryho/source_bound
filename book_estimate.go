package main

import (
	"log"
	"net/http"
)

// This is a preview, not a saved checkout quote. A representative US destination
// is used only because Lulu requires one; delivery is excluded from the result.
func (jobs *repositoryJobs) bookEstimateHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c := jobs.checkout
	if origin := r.Header.Get("Origin"); (origin != "" && origin != c.origin) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		writeAPIError(w, 403, "Request prices from this site.")
		return
	}
	job, err := jobs.find(r.Context(), r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return
	}
	if job.status != "ready" || !job.canDistribute(jobs.enforceLicense) || c.lulu == nil || !c.lulu.generatedFiles() || !c.lulu.supports(job) {
		writeAPIError(w, 409, "This book is not available for printing.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMetadataBytes)
	if err := r.ParseForm(); err != nil {
		writeAPIError(w, 400, "Invalid print options.")
		return
	}
	volumes, err := checkoutVolumes(r.PostForm, max(len(job.volumePages), job.printFileCount))
	if err != nil {
		writeAPIError(w, 400, err.Error())
		return
	}
	option, err := selectedPrintOption(r.PostForm.Get("print_option"))
	if err != nil {
		writeAPIError(w, 400, err.Error())
		return
	}
	copies, err := checkoutCopies(r.PostForm)
	if err != nil {
		writeAPIError(w, 400, err.Error())
		return
	}
	record, err := jobs.store.get(r.Context(), "snapshot", job.id)
	if err != nil {
		writeJobError(w, err)
		return
	}
	items := make([]luluQuoteItem, 0, len(volumes))
	for _, n := range volumes {
		if n < 1 || n > len(record.PrintPages) {
			writeAPIError(w, 400, "Invalid volume selection.")
			return
		}
		items = append(items, luluQuoteItem{PackageID: option.Package, Pages: record.PrintPages[n-1], Quantity: copies})
	}
	// Public museum address, never substituted for a customer's checkout address.
	address := luluAddress{Name: "Source Bound Estimate", Street1: "1280 Peachtree St NE", City: "Atlanta", State: "GA", Postcode: "30309", Country: "US", Phone: "+12025550123"}
	quote, err := c.lulu.quote(r.Context(), items, address)
	if err == nil {
		quote.vendorCost = 0
		quote.shipping = 0
		for _, cost := range quote.lineCosts {
			quote.vendorCost += cost
		}
		quote.atCost = record.AtCost
		err = pricePrintQuote(&quote, copies, len(volumes), c.marginCents, c.reserveBPS)
	}
	if err != nil {
		log.Printf("Book estimate for %s: %v", job.id, err)
		writeAPIError(w, 502, "Could not estimate book prices. Please try again.")
		return
	}
	type line struct {
		Volume int   `json:"volume"`
		Copies int   `json:"copies"`
		Unit   int64 `json:"unitCents"`
		Total  int64 `json:"totalCents"`
	}
	lines := make([]line, 0, len(volumes))
	for i, n := range volumes {
		lines = append(lines, line{n, copies, quote.unitAmounts[i], quote.unitAmounts[i] * int64(copies)})
	}
	writeFrontendJSON(w, map[string]any{"estimated": true, "booksCents": quote.booksAmount(), "lines": lines, "printOption": option.Label})
}
