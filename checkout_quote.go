package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func (jobs *repositoryJobs) printOptionsHTTP(w http.ResponseWriter, r *http.Request) {
	writeFrontendJSON(w, map[string]any{"options": printOptions, "bindings": []string{"Paperback", "Hardcover"}, "size": "8.5 × 11 inches", "paper": "60# white", "maxCopies": 10})
}

func (jobs *repositoryJobs) purchaseQuote(ctx context.Context, job repositoryJob, volumes []int, address luluAddress, option printOption, copies int, shipping string) (printQuote, error) {
	record, err := jobs.store.get(ctx, "snapshot", job.id)
	if err != nil {
		return printQuote{}, err
	}
	items := make([]luluQuoteItem, 0, len(volumes))
	for _, n := range volumes {
		if n < 1 || n > len(record.PrintPages) {
			return printQuote{}, errors.New("Invalid volume selection")
		}
		items = append(items, luluQuoteItem{PackageID: option.Package, Pages: record.PrintPages[n-1], Quantity: copies})
	}
	quote, err := jobs.checkout.lulu.quoteShipping(ctx, items, address, shipping)
	if err != nil {
		return printQuote{}, err
	}
	quote.atCost = record.AtCost
	if err := pricePrintQuote(&quote, copies, len(volumes), jobs.checkout.marginCents, jobs.checkout.reserveBPS); err != nil {
		return printQuote{}, err
	}
	for _, n := range volumes {
		if err := jobs.prepareHardcover(ctx, record, n, option.Package); err != nil {
			return printQuote{}, err
		}
	}
	quote.optionLabel = option.Label
	quote.address = address
	// Keep book prices fixed while offering each service at its quoted shipping cost.
	token, err := jobs.checkout.lulu.accessToken(ctx)
	if err != nil {
		return printQuote{}, err
	}
	seen := map[string]bool{}
	for _, service := range quote.services {
		if shipping != "" && service.Level != quote.shippingLevel {
			continue
		}
		if seen[service.Level] {
			continue
		}
		seen[service.Level] = true
		quote.choices = append(quote.choices, quotedShipping{Level: service.Level, Name: service.Name})
	}
	type result struct {
		index int
		cost  printQuote
		err   error
	}
	results := make(chan result, len(quote.choices))
	for i, choice := range quote.choices {
		if choice.Level == quote.shippingLevel {
			results <- result{index: i, cost: quote}
			continue
		}
		go func(i int, level string) {
			cost, err := jobs.checkout.lulu.costQuote(ctx, token, items, address, quote.services, level)
			results <- result{i, cost, err}
		}(i, choice.Level)
	}
	var quoteErr error
	for range quote.choices {
		r := <-results
		if r.err != nil {
			quoteErr = r.err
			continue
		}
		quote.choices[r.index].Shipping = r.cost.shipping
		quote.choices[r.index].VendorCost = r.cost.vendorCost
	}
	if quoteErr != nil {
		return printQuote{}, quoteErr
	}
	for _, n := range volumes {
		quote.linePages = append(quote.linePages, record.PrintPages[n-1])
	}
	return quote, nil
}

func (jobs *repositoryJobs) quoteCheckoutHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c := jobs.checkout
	if origin := r.Header.Get("Origin"); (origin != "" && origin != c.origin) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		writeAPIError(w, 403, "Request a quote from this site.")
		return
	}
	job, err := jobs.find(r.Context(), r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return
	}
	if job.status != "ready" || !job.canDistribute(jobs.enforceLicense) {
		writeAPIError(w, 403, "This book must be ready and approved for printing.")
		return
	}
	if c.lulu == nil || !c.lulu.generatedFiles() || !c.lulu.supports(job) {
		writeAPIError(w, 409, "Print options are unavailable for this book.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMetadataBytes)
	if err := r.ParseForm(); err != nil {
		writeAPIError(w, 400, "Invalid quote form.")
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
	address, err := quoteAddress(r)
	if err != nil {
		writeAPIError(w, 400, err.Error())
		return
	}
	quote, err := jobs.purchaseQuote(r.Context(), job, volumes, address, option, copies, r.PostForm.Get("shipping_level"))
	if err != nil {
		log.Printf("Print quote failed for %s: %v", job.id, err)
		writeAPIError(w, 502, "Could not price these options. Check the address or choose another print or delivery option.")
		return
	}
	tax, err := c.estimatePrintTax(r.Context(), quote, address)
	if err != nil {
		log.Printf("Tax estimate failed for %s: %v", job.id, err)
		writeAPIError(w, 502, "Could not estimate sales tax. Please try again.")
		return
	}
	quoteSecret := rand.Text()
	order := storedRecord{ID: rand.Text(), Kind: "order", QuoteTokenHash: fmt.Sprintf("%x", sha256.Sum256([]byte(quoteSecret))), OrderViewToken: rand.Text(), Snapshot: job.id, Repository: job.repository, Created: time.Now().Unix(),
		Volumes: volumes, Copies: copies, AtCost: quote.atCost, UnitAmounts: quote.unitAmounts, PrintOption: option.Label, Package: option.Package,
		Amount: quote.booksAmount(), Shipping: quote.shipping, Cost: quote.vendorCost, Destination: quote.destination,
		ShippingLevel: quote.shippingLevel, ShippingName: quote.shippingName, Tax: tax, Total: quote.booksAmount() + quote.shipping + tax, QuoteExpires: time.Now().Add(15 * time.Minute).Unix(), LuluStatus: "awaiting_payment"}
	order.Address = address
	order.ShippingChoices = quote.choices
	if order.Total > 99999999 {
		writeAPIError(w, 400, "The selected books exceed the checkout amount limit.")
		return
	}
	if err := jobs.store.putOrder(r.Context(), &order); err != nil {
		writeJobError(w, err)
		return
	}
	type line struct {
		Volume int   `json:"volume"`
		Pages  int   `json:"pages"`
		Copies int   `json:"copies"`
		Unit   int64 `json:"unitCents"`
		Total  int64 `json:"totalCents"`
	}
	var lines []line
	for i, n := range volumes {
		lines = append(lines, line{n, quote.linePages[i], copies, quote.unitAmounts[i], quote.unitAmounts[i] * int64(copies)})
	}
	writeFrontendJSON(w, map[string]any{"quoteId": order.ID + "." + quoteSecret, "expiresAt": order.QuoteExpires, "lines": lines, "printOption": option.Label,
		"booksCents": order.Amount, "shippingCents": order.Shipping, "taxCents": tax, "totalCents": order.Total, "shippingLevel": quote.shippingLevel, "shippingOptions": quote.services, "sandbox": !c.live, "atCost": quote.atCost})
}

func (jobs *repositoryJobs) checkoutSavedQuote(w http.ResponseWriter, r *http.Request, job repositoryJob, token string) {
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
		order, err := jobs.store.get(r.Context(), "order", id)
		if err != nil {
			writeJobError(w, err)
			return
		}
		if subtle.ConstantTimeCompare([]byte(order.QuoteTokenHash), []byte(fmt.Sprintf("%x", sha256.Sum256([]byte(secret))))) != 1 {
			writeAPIError(w, http.StatusNotFound, "Quote not found.")
			return
		}
		if order.Snapshot != job.id || (order.Session == "" && order.AtCost != job.atCost) || order.QuoteExpires == 0 || order.QuoteExpires < time.Now().Unix() || order.Paid > 0 || !supportedPrintPackage(order.Package) || len(order.UnitAmounts) != len(order.Volumes) {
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
			if err := jobs.store.putOrder(r.Context(), &order); err != nil {
				if errors.Is(err, errConflict) {
					continue
				}
				writeJobError(w, err)
				return
			}
		}
		quote := printQuote{shipping: order.Shipping, vendorCost: order.Cost, destination: order.Destination, shippingLevel: order.ShippingLevel,
			unitAmounts: order.UnitAmounts, copies: order.Copies, optionLabel: order.PrintOption, sessionExpires: order.SessionExpires, shippingName: order.ShippingName,
			address: order.Address, choices: order.ShippingChoices}
		session, err := jobs.checkout.createSession(r.Context(), job, order.ID, order.OrderViewToken, order.Volumes, quote)
		if errors.Is(err, errStripeInFlight) {
			continue
		}
		if err != nil {
			log.Printf("Create quoted checkout for %s: %v", order.ID, err)
			writeAPIError(w, 502, "Could not open Stripe Checkout. Please try again.")
			return
		}
		if err := jobs.store.update(r.Context(), "order", order.ID, func(saved *storedRecord) error {
			if saved.Session != "" && saved.Session != session.ID {
				return errConflict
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

func (c *checkoutConfig) estimatePrintTax(ctx context.Context, quote printQuote, address luluAddress) (int64, error) {
	if c.taxCode == "" {
		return 0, nil
	}
	values := url.Values{}
	values.Set("currency", "usd")
	values.Set("customer_details[address_source]", "shipping")
	for k, v := range map[string]string{"line1": address.Street1, "line2": address.Street2, "city": address.City, "state": address.State, "postal_code": address.Postcode, "country": address.Country} {
		values.Set("customer_details[address]["+k+"]", v)
	}
	for i, unit := range quote.unitAmounts {
		prefix := fmt.Sprintf("line_items[%d]", i)
		values.Set(prefix+"[amount]", strconv.FormatInt(unit*int64(quote.copies), 10))
		values.Set(prefix+"[quantity]", strconv.Itoa(quote.copies))
		values.Set(prefix+"[reference]", strconv.Itoa(i))
		values.Set(prefix+"[tax_code]", c.taxCode)
		values.Set(prefix+"[tax_behavior]", "exclusive")
	}
	values.Set("shipping_cost[amount]", strconv.FormatInt(quote.shipping, 10))
	values.Set("shipping_cost[tax_code]", "txcd_92010001")
	values.Set("shipping_cost[tax_behavior]", "exclusive")
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.stripe.com/v1/tax/calculations", strings.NewReader(values.Encode()))
	if err != nil {
		return 0, err
	}
	request.SetBasicAuth(c.key, "")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := c.client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return 0, fmt.Errorf("Stripe tax HTTP %d", response.StatusCode)
	}
	var result struct {
		Currency string `json:"currency"`
		Total    int64  `json:"amount_total"`
		Tax      int64  `json:"tax_amount_exclusive"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&result); err != nil {
		return 0, errors.New("Invalid Stripe tax estimate")
	}
	if result.Currency != "usd" || result.Tax < 0 || result.Total != quote.booksAmount()+quote.shipping+result.Tax {
		return 0, errors.New("Stripe returned inconsistent tax totals")
	}
	return result.Tax, nil
}
