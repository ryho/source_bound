package main

import (
	"bytes"
	"context"
	"crypto/sha256"

	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

type printQuote struct {
	shipping, vendorCost   int64
	destination            string
	shippingLevel          string
	lineCosts, unitAmounts []int64
	linePages              []int
	shippingName           string
	copies                 int
	optionLabel            string
	services               []shippingService
	address                luluAddress
	choices                []quotedShipping
	sessionExpires         int64
	atCost                 bool
}

type shippingService struct {
	Level   string `json:"level"`
	Name    string `json:"name"`
	Cost    int64  `json:"costCents"`
	MinDate string `json:"minDate,omitempty"`
	MaxDate string `json:"maxDate,omitempty"`
}

// quotedShipping keeps the exact vendor cost for each selectable service.
type quotedShipping struct {
	Level, Name, StripeRate string
	Shipping, VendorCost    int64
}

type luluQuoteItem struct {
	PackageID string `json:"pod_package_id"`
	Pages     int    `json:"page_count"`
	Quantity  int    `json:"quantity"`
}

func (a luluAddress) validDestination() bool {
	zip, suffix, extra := strings.Cut(a.Postcode, "-")
	return a.Country == "US" && len(a.State) == 2 && strings.Trim(a.State, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" &&
		len(zip) == 5 && strings.Trim(zip, "0123456789") == "" &&
		(!extra || (len(suffix) == 4 && strings.Trim(suffix, "0123456789") == "")) &&
		a.Street1 != "" && a.City != ""
}

func (a luluAddress) complete() bool {
	return a.validDestination() && a.Name != "" && a.Phone != "" && a.Email != ""
}

func (a luluAddress) destinationKey() string {
	zip, _, _ := strings.Cut(a.Postcode, "-")
	parts := []string{a.Street1, a.Street2, a.City, a.State, zip, a.Country}
	for i, part := range parts {
		parts[i] = strings.Map(func(r rune) rune {
			switch {
			case unicode.IsLetter(r):
				return unicode.ToLower(r)
			case unicode.IsDigit(r):
				return r
			default:
				return -1
			}
		}, part)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, "\x00"))))
}

func quoteAddress(r *http.Request) (luluAddress, error) {
	address := luluAddress{
		Name: strings.TrimSpace(r.PostForm.Get("shipping_name")), Phone: strings.TrimSpace(r.PostForm.Get("shipping_phone")),
		Street1: strings.TrimSpace(r.PostForm.Get("shipping_line1")), Street2: strings.TrimSpace(r.PostForm.Get("shipping_line2")),
		City: strings.TrimSpace(r.PostForm.Get("shipping_city")), State: strings.ToUpper(strings.TrimSpace(r.PostForm.Get("shipping_state"))),
		Postcode: strings.TrimSpace(r.PostForm.Get("shipping_zip")), Country: "US",
	}
	if !address.validDestination() || address.Name == "" || address.Phone == "" {
		return address, errors.New("Enter a complete US shipping address and phone number.")
	}
	return address, nil
}

func (jobs *repositoryJobs) quoteForPrint(ctx context.Context, job repositoryJob, volumes []int, address luluAddress) (printQuote, error) {
	if len(volumes) == 0 {
		volumes = []int{1}
	}
	items := make([]luluQuoteItem, 0, len(volumes))
	for _, number := range volumes {
		item := luluQuoteItem{Quantity: 1}
		record, err := jobs.store.get(ctx, "snapshot", job.id)
		if err != nil {
			return printQuote{}, err
		}
		if number < 1 || number > len(record.PrintPages) {
			return printQuote{}, errNotFound
		}
		item.Pages = record.PrintPages[number-1]
		item.PackageID = jobs.checkout.lulu.packageID
		items = append(items, item)
	}
	return jobs.checkout.lulu.quote(ctx, items, address)
}

func (c *luluConfig) quote(ctx context.Context, items []luluQuoteItem, address luluAddress) (printQuote, error) {
	return c.quoteShipping(ctx, items, address, "")
}

func (c *luluConfig) quoteShipping(ctx context.Context, items []luluQuoteItem, address luluAddress, wanted string) (printQuote, error) {
	token, err := c.accessToken(ctx)
	if err != nil {
		return printQuote{}, err
	}
	services, err := c.shippingServices(ctx, token, items, address)
	if err != nil {
		return printQuote{}, err
	}
	level := services[0].Level
	if wanted != "" {
		found := false
		for _, service := range services {
			if service.Level == wanted {
				level = wanted
				found = true
				break
			}
		}
		if !found {
			return printQuote{}, errors.New("That delivery service is unavailable for these books and address")
		}
	}
	return c.costQuote(ctx, token, items, address, services, level)
}

func (c *luluConfig) costQuote(ctx context.Context, token string, items []luluQuoteItem, address luluAddress, services []shippingService, level string) (printQuote, error) {
	payload, err := json.Marshal(struct {
		Items    []luluQuoteItem `json:"line_items"`
		Address  luluAddress     `json:"shipping_address"`
		Shipping string          `json:"shipping_option"`
	}{items, address, level})
	if err != nil {
		return printQuote{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiOrigin()+"/print-job-cost-calculations/", bytes.NewReader(payload))
	if err != nil {
		return printQuote{}, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	var result struct {
		Currency string `json:"currency"`
		Total    string `json:"total_cost_incl_tax"`
		Lines    []struct {
			Total string `json:"total_cost_incl_tax"`
		} `json:"line_item_costs"`
		Shipping struct {
			PreTax string `json:"total_cost_excl_tax"`
		} `json:"shipping_cost"`
	}
	if err := c.request(request, http.StatusCreated, &result); err != nil {
		return printQuote{}, fmt.Errorf("Lulu cost calculation: %w", err)
	}
	shipping, shippingErr := dollarsToCents(result.Shipping.PreTax)
	total, totalErr := dollarsToCents(result.Total)
	if result.Currency != "USD" || shippingErr != nil || totalErr != nil || total < shipping {
		return printQuote{}, errors.New("Lulu did not return a valid USD quote")
	}
	quote := printQuote{shipping: shipping, vendorCost: total, destination: address.destinationKey(), shippingLevel: level, services: services}
	for _, service := range services {
		if service.Level == level {
			quote.shippingName = service.Name
			break
		}
	}
	for _, line := range result.Lines {
		cost, err := dollarsToCents(line.Total)
		if err != nil {
			return printQuote{}, errors.New("Lulu returned invalid per-volume costs")
		}
		quote.lineCosts = append(quote.lineCosts, cost)
	}
	return quote, nil
}

func (c *luluConfig) cheapestShipping(ctx context.Context, token string, items []luluQuoteItem, address luluAddress) (string, error) {
	services, err := c.shippingServices(ctx, token, items, address)
	if err != nil {
		return "", err
	}
	return services[0].Level, nil
}

func (c *luluConfig) shippingServices(ctx context.Context, token string, items []luluQuoteItem, address luluAddress) ([]shippingService, error) {
	payload, err := json.Marshal(map[string]any{"currency": "USD", "line_items": items, "shipping_address": map[string]string{
		"name": address.Name, "street1": address.Street1, "street2": address.Street2, "city": address.City, "state": address.State,
		"country": address.Country, "postcode": address.Postcode, "phone_number": address.Phone,
	}})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiOrigin()+"/shipping-options/", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	var options []struct {
		Level        string          `json:"level"`
		Currency     string          `json:"currency"`
		Cost         json.RawMessage `json:"cost_excl_tax"`
		BusinessOnly bool            `json:"business_only"`
		Name         string          `json:"carrier_service_name"`
		MinDate      string          `json:"min_delivery_date"`
		MaxDate      string          `json:"max_delivery_date"`
	}
	if err := c.request(request, http.StatusOK, &options); err != nil {
		return nil, fmt.Errorf("Lulu shipping options: %w", err)
	}
	var services []shippingService
	for _, option := range options {
		switch option.Level {
		case "MAIL", "PRIORITY_MAIL", "GROUND_HD", "GROUND_BUS", "GROUND", "EXPEDITED", "EXPRESS":
		default:
			continue
		}
		var value string
		if err := json.Unmarshal(option.Cost, &value); err != nil {
			value = string(option.Cost)
		}
		cost, err := dollarsToCents(value)
		if option.Currency != "USD" || err != nil || option.BusinessOnly {
			continue
		}
		name := option.Name
		if name == "" {
			name = option.Level
		}
		services = append(services, shippingService{option.Level, name, cost, option.MinDate, option.MaxDate})
	}
	if len(services) == 0 {
		return nil, errors.New("Lulu returned no available USD shipping service")
	}
	sort.SliceStable(services, func(i, j int) bool { return services[i].Cost < services[j].Cost })
	return services, nil
}

func dollarsToCents(value string) (int64, error) {
	dollars, cents, fraction := strings.Cut(value, ".")
	if !fraction {
		cents = "00"
	} else if len(cents) == 1 {
		cents += "0"
	}
	if dollars == "" || len(cents) != 2 || strings.Trim(dollars+cents, "0123456789") != "" {
		return 0, errors.New("invalid currency amount")
	}
	return strconv.ParseInt(dollars+cents, 10, 64)
}
