package app

import (
	"crypto/rand"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	apiv1 "sourcebound/api/v1"
	checkoutpkg "sourcebound/internal/checkout"
	printingpkg "sourcebound/internal/printing"
	storepkg "sourcebound/internal/store"
)

func (jobs *application) startCheckoutHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c := jobs.checkout
	if origin := r.Header.Get("Origin"); (origin != "" && origin != c.Origin) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		writeAPIError(w, http.StatusForbidden, "Start checkout from the repository page.")
		return
	}
	ctx := r.Context()
	job, err := jobs.snapshots().Find(ctx, r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return
	}
	if job.Status != "ready" {
		writeAPIError(w, http.StatusConflict, "The PDF needs to be ready before checkout.")
		return
	}
	if !job.CanDistribute(jobs.enforceLicense) {
		writeAPIError(w, http.StatusForbidden, "This snapshot needs a license review before checkout.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMetadataBytes)
	form := &apiv1.PrintRequest{}
	if err := bindForm(r, form); err != nil {
		writeAPIError(w, http.StatusBadRequest, "Invalid checkout form.")
		return
	}
	if quoteID := form.QuoteId; quoteID != "" {
		jobs.checkoutSavedQuote(w, r, job, quoteID)
		return
	}
	if job.AtCost && (c.Lulu == nil || !c.Lulu.GeneratedFiles()) {
		writeAPIError(w, http.StatusConflict, "At-cost checkout requires a current Lulu quote.")
		return
	}
	volumes, err := checkoutpkg.CheckoutVolumes(form, max(len(job.VolumePages), job.PrintFileCount))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	amount := c.Amount * int64(max(1, len(volumes)))
	if amount > 99999999 {
		writeAPIError(w, http.StatusBadRequest, "The selected volumes exceed the checkout amount limit.")
		return
	}
	var fulfillment string
	var quote printingpkg.PrintQuote
	var packageID string
	if c.Lulu != nil {
		if !c.Lulu.Supports(job) {
			writeAPIError(w, http.StatusConflict, "Lulu print files are unavailable for this snapshot.")
			return
		}
		fulfillment = "awaiting_payment"
		if c.Lulu.GeneratedFiles() {
			packageID = c.Lulu.PackageID
			address, err := quoteAddress(form)
			if err != nil {
				writeAPIError(w, http.StatusBadRequest, err.Error())
				return
			}
			option, optionErr := printingpkg.SelectedPrintOption(form.PrintOption)
			copies, copyErr := printingpkg.CheckoutCopies(form)
			if optionErr != nil || copyErr != nil {
				writeAPIError(w, http.StatusBadRequest, "Choose valid printing options and copy quantity.")
				return
			}
			quote, err = jobs.checkoutService().PurchaseQuote(ctx, job, volumes, address, option, copies, form.ShippingLevel)
			if err != nil {
				log.Printf("quote Lulu shipping for snapshot %s: %v", job.Id, err)
				writeAPIError(w, http.StatusBadGateway, "Could not quote standard shipping. Check the address and try again.")
				return
			}
			amount = quote.BooksAmount()
			packageID = option.Package
			if quote.Shipping > 99999999-amount {
				writeAPIError(w, http.StatusBadRequest, "The order exceeds the checkout amount limit.")
				return
			}
		}
	}
	orderID := rand.Text()
	record := storepkg.StoredRecord{ID: orderID, Kind: "order", OrderViewToken: rand.Text(), Snapshot: job.Id, Repository: job.Repository, Created: time.Now().Unix(), Amount: amount, LuluStatus: fulfillment, Volumes: volumes, Package: packageID, Shipping: quote.Shipping, ShippingLevel: quote.ShippingLevel, Cost: quote.VendorCost, Destination: quote.Destination, Copies: quote.Copies, UnitAmounts: quote.UnitAmounts, PrintOption: quote.OptionLabel, Address: quote.Address, ShippingChoices: quote.Choices}
	if err := jobs.store.PutOrder(ctx, &record); err != nil {
		writeJobError(w, err)
		return
	}
	session, err := c.CreateSession(ctx, job, orderID, record.OrderViewToken, volumes, quote)
	if err != nil {
		log.Printf("create Stripe Checkout Session for order %s: %v", orderID, err)
		writeAPIError(w, http.StatusBadGateway, "Could not open Stripe Checkout. Return to the repository page and try again.")
		return
	}
	if err := jobs.store.Update(ctx, "order", orderID, func(r *storepkg.StoredRecord) error {
		if r.Session != "" && r.Session != session.ID {
			return storepkg.ErrConflict
		}
		r.Session = session.ID
		r.ShippingChoices = session.Choices
		return nil
	}); err != nil {
		writeJobError(w, err)
		return
	}
	http.Redirect(w, r, session.URL, http.StatusSeeOther)
}

func (jobs *application) stripeWebhookHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	// API Gateway's HTTP adapter splits comma-separated headers into values.
	// Reassemble Stripe's timestamp and signature(s) before verifying them.
	signature := strings.Join(r.Header.Values("Stripe-Signature"), ",")
	if err != nil || !checkoutpkg.ValidStripeSignature(body, signature, jobs.checkout.WebhookSecret, time.Now()) {
		stamp := int64(0)
		for _, part := range strings.Split(signature, ",") {
			key, value, _ := strings.Cut(strings.TrimSpace(part), "=")
			if key == "t" {
				stamp, _ = strconv.ParseInt(value, 10, 64)
			}
		}
		log.Printf("Rejected Stripe webhook: read_error=%t signature_present=%t payload_bytes=%d timestamp_skew_seconds=%d", err != nil, signature != "", len(body), time.Now().Unix()-stamp)
		writeAPIError(w, http.StatusBadRequest, "Invalid Stripe webhook signature or body.")
		return
	}
	var event apiv1.StripeEvent
	if err := json.Unmarshal(body, &event); err != nil {
		writeAPIError(w, http.StatusBadRequest, "Invalid Stripe webhook event.")
		return
	}
	session := event.GetData().GetObject()
	if session != nil && event.Livemode == jobs.checkout.Live && (event.Type == "checkout.session.completed" || event.Type == "checkout.session.async_payment_succeeded") &&
		session.PaymentStatus == "paid" && session.Currency == "usd" && jobs.checkout.MatchesSessionMode(session.Id) && session.ClientReferenceId != "" {
		details := session.TotalDetails
		if details == nil || details.AmountShipping < 0 || details.AmountDiscount != 0 || details.AmountTax < 0 ||
			session.AmountSubtotal <= 0 || session.AmountTotal < session.AmountSubtotal || session.AmountTotal-session.AmountSubtotal < details.AmountShipping ||
			session.AmountTotal-session.AmountSubtotal-details.AmountShipping != details.AmountTax {
			writeAPIError(w, http.StatusBadRequest, "Unexpected Stripe Checkout totals.")
			return
		}
		shipping := session.ShippingDetails
		if collected := session.GetCollectedInformation().GetShippingDetails(); collected != nil {
			shipping = collected
		}
		address := printingpkg.LuluAddress{Email: session.GetCustomerDetails().GetEmail(), Phone: session.GetCustomerDetails().GetPhone()}
		if shipping.GetAddress() != nil {
			address.Name = shipping.Name
			address.Street1, address.Street2 = shipping.Address.Line1, shipping.Address.Line2
			address.City, address.State = shipping.Address.City, shipping.Address.State
			address.Country, address.Postcode = shipping.Address.Country, shipping.Address.PostalCode
		}
		rate := session.GetShippingCost().GetShippingRate()
		local := session.GetPresentmentDetails()
		presentment := storepkg.Presentment{Currency: local.GetPresentmentCurrency(), Amount: local.GetPresentmentAmount()}
		if err := jobs.fulfillment().RecordPaymentWithRate(r.Context(), session.ClientReferenceId, session.Id, session.AmountSubtotal,
			details.AmountShipping, details.AmountTax, session.AmountTotal, address, rate, presentment); err != nil {
			writeJobError(w, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
