package app

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	apiv1 "sourcebound/api/v1"
	checkoutpkg "sourcebound/internal/checkout"
	printingpkg "sourcebound/internal/printing"
	snapshotpkg "sourcebound/internal/snapshot"
	storepkg "sourcebound/internal/store"
)

func (jobs *application) printOptionsHTTP(w http.ResponseWriter, r *http.Request) {
	result := &apiv1.PrintOptions{Bindings: []string{"Paperback", "Hardcover"}, Size: "8.5 × 11 inches", Paper: "60# white", MaxCopies: 10, ShippingCountries: printingpkg.ShippingCountries()}
	for _, opt := range printingpkg.PrintOptions {
		result.Options = append(result.Options, &apiv1.PrintOption{Id: opt.ID, Label: opt.Label})
	}
	writeFrontendJSON(w, result)
}

func (jobs *application) quoteCheckoutHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c := jobs.checkout
	if origin := r.Header.Get("Origin"); (origin != "" && origin != c.Origin) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		writeAPIError(w, 403, "Request a quote from this site.")
		return
	}
	job, err := jobs.snapshots().Find(r.Context(), r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return
	}
	if job.Status != "ready" || !job.CanDistribute(jobs.enforceLicense) {
		writeAPIError(w, 403, "This book must be ready and approved for printing.")
		return
	}
	if c.Lulu == nil || !c.Lulu.GeneratedFiles() || !c.Lulu.Supports(job) {
		writeAPIError(w, 409, "Print options are unavailable for this book.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMetadataBytes)
	form := &apiv1.PrintRequest{}
	if err := bindForm(r, form); err != nil {
		writeAPIError(w, 400, "Invalid quote form.")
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
	address, err := quoteAddress(form)
	if err != nil {
		writeAPIError(w, 400, err.Error())
		return
	}
	quote, err := jobs.checkoutService().PurchaseQuote(r.Context(), job, volumes, address, option, copies, form.ShippingLevel)
	if err != nil {
		log.Printf("Print quote failed for %s: %v", job.Id, err)
		writeAPIError(w, 502, "Could not price these options. Check the address or choose another print or delivery option.")
		return
	}
	tax, err := c.EstimatePrintTax(r.Context(), quote, address)
	if err != nil {
		log.Printf("Tax estimate failed for %s: %v", job.Id, err)
		writeAPIError(w, 502, "Could not estimate sales tax. Please try again.")
		return
	}
	quoteSecret := rand.Text()
	order := storepkg.StoredRecord{ID: rand.Text(), Kind: "order", QuoteTokenHash: fmt.Sprintf("%x", sha256.Sum256([]byte(quoteSecret))), OrderViewToken: rand.Text(), Snapshot: job.Id, Repository: job.Repository, Created: time.Now().Unix(),
		Volumes: volumes, Copies: copies, AtCost: quote.AtCost, UnitAmounts: quote.UnitAmounts, PrintOption: option.Label, Package: option.Package,
		Amount: quote.BooksAmount(), Shipping: quote.Shipping, Cost: quote.VendorCost, Destination: quote.Destination,
		ShippingLevel: quote.ShippingLevel, ShippingName: quote.ShippingName, Tax: tax, Total: quote.BooksAmount() + quote.Shipping + tax, QuoteExpires: time.Now().Add(15 * time.Minute).Unix(), LuluStatus: "awaiting_payment"}
	order.Address = address
	order.ShippingChoices = quote.Choices
	if order.Total > 99999999 {
		writeAPIError(w, 400, "The selected books exceed the checkout amount limit.")
		return
	}
	if err := jobs.store.PutOrder(r.Context(), &order); err != nil {
		writeJobError(w, err)
		return
	}
	result := &apiv1.CheckoutQuote{QuoteId: order.ID + "." + quoteSecret, ExpiresAt: order.QuoteExpires, Lines: quote.PriceLines(volumes, copies), PrintOption: option.Label,
		BooksCents: order.Amount, ShippingCents: order.Shipping, TaxCents: tax, TotalCents: order.Total, ShippingLevel: quote.ShippingLevel, Sandbox: !c.Live, AtCost: quote.AtCost}
	for _, svc := range quote.Services {
		result.ShippingOptions = append(result.ShippingOptions, &apiv1.ShippingOption{Level: svc.Level, Name: svc.Name, CostCents: svc.Cost, MinDate: svc.MinDate, MaxDate: svc.MaxDate})
	}
	writeFrontendJSON(w, result)
}

func (jobs *application) checkoutSavedQuote(w http.ResponseWriter, r *http.Request, job snapshotpkg.Job, token string) {
	id, secret, ok := strings.Cut(token, ".")
	if !ok || !validOrderCredential(id) || !validOrderCredential(secret) {
		writeAPIError(w, http.StatusNotFound, "Quote not found.")
		return
	}
	for attempt := range 6 {
		if attempt > 0 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(time.Duration(attempt) * 150 * time.Millisecond):
			}
		}
		order, err := jobs.store.Get(r.Context(), "order", id)
		if err != nil {
			writeJobError(w, err)
			return
		}
		if subtle.ConstantTimeCompare([]byte(order.QuoteTokenHash), []byte(fmt.Sprintf("%x", sha256.Sum256([]byte(secret))))) != 1 {
			writeAPIError(w, http.StatusNotFound, "Quote not found.")
			return
		}
		if order.Snapshot != job.Id || (order.Session == "" && order.AtCost != job.AtCost) || order.QuoteExpires == 0 || order.QuoteExpires < time.Now().Unix() || order.Paid > 0 || !printingpkg.SupportedPrintPackage(order.Package) || len(order.UnitAmounts) != len(order.Volumes) {
			writeAPIError(w, 409, "This quote has expired or is unavailable. Please get an updated price.")
			return
		}
		if len(order.ShippingChoices) > 5 {
			writeAPIError(w, 409, "Choose a shipping service and request a new quote.")
			return
		}
		if order.CheckoutURL != "" {
			http.Redirect(w, r, order.CheckoutURL, http.StatusSeeOther)
			return
		}
		if order.SessionExpires == 0 {
			order.SessionExpires = time.Now().Add(31 * time.Minute).Unix()
			if err := jobs.store.PutOrder(r.Context(), &order); err != nil {
				if errors.Is(err, storepkg.ErrConflict) {
					continue
				}
				writeJobError(w, err)
				return
			}
		}
		quote := printingpkg.PrintQuote{Shipping: order.Shipping, VendorCost: order.Cost, Destination: order.Destination, ShippingLevel: order.ShippingLevel,
			UnitAmounts: order.UnitAmounts, Copies: order.Copies, OptionLabel: order.PrintOption, SessionExpires: order.SessionExpires, ShippingName: order.ShippingName,
			Address: order.Address, Choices: order.ShippingChoices}
		session, err := jobs.checkout.CreateSession(r.Context(), job, order.ID, order.OrderViewToken, order.Volumes, quote)
		if errors.Is(err, checkoutpkg.ErrStripeInFlight) {
			continue
		}
		if err != nil {
			log.Printf("Create quoted checkout for %s: %v", order.ID, err)
			writeAPIError(w, 502, "Could not open Stripe Checkout. Please try again.")
			return
		}
		if err := jobs.store.Update(r.Context(), "order", order.ID, func(saved *storepkg.StoredRecord) error {
			if saved.Session != "" && saved.Session != session.ID {
				return storepkg.ErrConflict
			}
			if saved.CheckoutURL != "" {
				return nil
			}
			saved.Session = session.ID
			saved.CheckoutURL = session.URL
			saved.ShippingChoices = session.Choices
			return nil
		}); err != nil {
			writeJobError(w, err)
			return
		}
		http.Redirect(w, r, session.URL, http.StatusSeeOther)
		return
	}
	w.Header().Set("Retry-After", "2")
	writeAPIError(w, http.StatusServiceUnavailable, "Checkout is still opening. Please try again in a moment.")
}
