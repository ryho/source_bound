package app

import (
	"log"
	"net/http"

	apiv1 "sourcebound/api/v1"
	checkoutpkg "sourcebound/internal/checkout"
	fulfillmentpkg "sourcebound/internal/fulfillment"
	printingpkg "sourcebound/internal/printing"
)

// This is a preview, not a saved checkout quote. A representative US destination
// is used only because Lulu requires one; delivery is excluded from the result.
func (jobs *application) bookEstimateHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c := jobs.checkout
	if origin := r.Header.Get("Origin"); (origin != "" && origin != c.Origin) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		writeAPIError(w, 403, "Request prices from this site.")
		return
	}
	job, err := jobs.snapshots().Find(r.Context(), r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return
	}
	if job.Status != "ready" || !job.CanDistribute(jobs.enforceLicense) || c.Lulu == nil || !c.Lulu.GeneratedFiles() || !c.Lulu.Supports(job) {
		writeAPIError(w, 409, "This book is not available for printing.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMetadataBytes)
	form := &apiv1.PrintRequest{}
	if err := bindForm(r, form); err != nil {
		writeAPIError(w, 400, "Invalid print options.")
		return
	}
	volumes, err := checkoutpkg.CheckoutVolumes(form, max(len(job.VolumePages), job.PrintFileCount))
	if err != nil {
		writeAPIError(w, 400, err.Error())
		return
	}
	option, err := printingpkg.SelectedPrintOption(form.PrintOption)
	if err != nil {
		writeAPIError(w, 400, err.Error())
		return
	}
	copies, err := printingpkg.CheckoutCopies(form)
	if err != nil {
		writeAPIError(w, 400, err.Error())
		return
	}
	record, err := jobs.store.Get(r.Context(), "snapshot", job.Id)
	if err != nil {
		writeJobError(w, err)
		return
	}
	items := make([]fulfillmentpkg.LuluQuoteItem, 0, len(volumes))
	for _, n := range volumes {
		if n < 1 || n > len(record.PrintPages) {
			writeAPIError(w, 400, "Invalid volume selection.")
			return
		}
		items = append(items, fulfillmentpkg.LuluQuoteItem{PackageID: option.Package, Pages: record.PrintPages[n-1], Quantity: copies})
	}
	// Public museum address, never substituted for a customer's checkout address.
	address := printingpkg.LuluAddress{Name: "Source Bound Estimate", Street1: "1280 Peachtree St NE", City: "Atlanta", State: "GA", Postcode: "30309", Country: "US", Phone: "+12025550123"}
	quote, err := c.Lulu.Quote(r.Context(), items, address)
	if err == nil {
		quote.VendorCost = 0
		quote.Shipping = 0
		for _, cost := range quote.LineCosts {
			quote.VendorCost += cost
		}
		quote.AtCost = record.AtCost
		err = printingpkg.PricePrintQuote(&quote, copies, len(volumes), c.MarginCents, c.ReserveBPS)
	}
	if err != nil {
		log.Printf("Book estimate for %s: %v", job.Id, err)
		writeAPIError(w, 502, "Could not estimate book prices. Please try again.")
		return
	}
	writeFrontendJSON(w, &apiv1.BookEstimate{Estimated: true, BooksCents: quote.BooksAmount(), Lines: quote.PriceLines(volumes, copies), PrintOption: option.Label})
}
