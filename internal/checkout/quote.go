package checkout

import (
	"context"
	"errors"
	fulfillmentpkg "sourcebound/internal/fulfillment"
	printingpkg "sourcebound/internal/printing"
	snapshotpkg "sourcebound/internal/snapshot"
	storepkg "sourcebound/internal/store"
)

type Service struct {
	Store       *storepkg.DynamoStore
	Config      *CheckoutConfig
	Fulfillment *fulfillmentpkg.Service
}

func (jobs *Service) PurchaseQuote(ctx context.Context, job snapshotpkg.Job, volumes []int, address printingpkg.LuluAddress, option printingpkg.PrintOption, copies int, shipping string) (printingpkg.PrintQuote, error) {
	record, err := jobs.Store.Get(ctx, "snapshot", job.Id)
	if err != nil {
		return printingpkg.PrintQuote{}, err
	}
	items := make([]fulfillmentpkg.LuluQuoteItem, 0, len(volumes))
	for _, n := range volumes {
		if n < 1 || n > len(record.PrintPages) {
			return printingpkg.PrintQuote{}, errors.New("Invalid volume selection")
		}
		items = append(items, fulfillmentpkg.LuluQuoteItem{PackageID: option.Package, Pages: record.PrintPages[n-1], Quantity: copies})
	}
	quote, err := jobs.Config.Lulu.QuoteShipping(ctx, items, address, shipping)
	if err != nil {
		return printingpkg.PrintQuote{}, err
	}
	quote.AtCost = record.AtCost
	if err := printingpkg.PricePrintQuote(&quote, copies, len(volumes), jobs.Config.MarginCents, jobs.Config.ReserveBPS); err != nil {
		return printingpkg.PrintQuote{}, err
	}
	for _, n := range volumes {
		if err := jobs.Fulfillment.PrepareHardcover(ctx, record, n, option.Package); err != nil {
			return printingpkg.PrintQuote{}, err
		}
	}
	quote.OptionLabel = option.Label
	quote.Address = address
	// Keep book prices fixed while offering each service at its quoted shipping cost.
	token, err := jobs.Config.Lulu.AccessToken(ctx)
	if err != nil {
		return printingpkg.PrintQuote{}, err
	}
	seen := map[string]bool{}
	for _, service := range quote.Services {
		if shipping != "" && service.Level != quote.ShippingLevel {
			continue
		}
		if seen[service.Level] {
			continue
		}
		seen[service.Level] = true
		quote.Choices = append(quote.Choices, printingpkg.QuotedShipping{Level: service.Level, Name: service.Name})
	}
	type result struct {
		index int
		cost  printingpkg.PrintQuote
		err   error
	}
	results := make(chan result, len(quote.Choices))
	for i, choice := range quote.Choices {
		if choice.Level == quote.ShippingLevel {
			results <- result{index: i, cost: quote}
			continue
		}
		go func(i int, level string) {
			cost, err := jobs.Config.Lulu.CostQuote(ctx, token, items, address, quote.Services, level)
			results <- result{i, cost, err}
		}(i, choice.Level)
	}
	var quoteErr error
	for range quote.Choices {
		r := <-results
		if r.err != nil {
			quoteErr = r.err
			continue
		}
		quote.Choices[r.index].Shipping = r.cost.Shipping
		quote.Choices[r.index].VendorCost = r.cost.VendorCost
	}
	if quoteErr != nil {
		return printingpkg.PrintQuote{}, quoteErr
	}
	for _, n := range volumes {
		quote.LinePages = append(quote.LinePages, record.PrintPages[n-1])
	}
	return quote, nil
}

func (jobs *Service) QuoteForPrint(ctx context.Context, job snapshotpkg.Job, volumes []int, address printingpkg.LuluAddress) (printingpkg.PrintQuote, error) {
	if len(volumes) == 0 {
		volumes = []int{1}
	}
	items := make([]fulfillmentpkg.LuluQuoteItem, 0, len(volumes))
	for _, number := range volumes {
		item := fulfillmentpkg.LuluQuoteItem{Quantity: 1}
		record, err := jobs.Store.Get(ctx, "snapshot", job.Id)
		if err != nil {
			return printingpkg.PrintQuote{}, err
		}
		if number < 1 || number > len(record.PrintPages) {
			return printingpkg.PrintQuote{}, storepkg.ErrNotFound
		}
		item.Pages = record.PrintPages[number-1]
		item.PackageID = jobs.Config.Lulu.PackageID
		items = append(items, item)
	}
	return jobs.Config.Lulu.Quote(ctx, items, address)
}
