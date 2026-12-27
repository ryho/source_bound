package fulfillment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"

	printingpkg "sourcebound/internal/printing"
)

type LuluQuoteItem struct {
	PackageID string `json:"pod_package_id"`
	Pages     int    `json:"page_count"`
	Quantity  int    `json:"quantity"`
}

func (c *LuluConfig) Quote(ctx context.Context, items []LuluQuoteItem, address printingpkg.LuluAddress) (printingpkg.PrintQuote, error) {
	return c.QuoteShipping(ctx, items, address, "")
}

func (c *LuluConfig) QuoteShipping(ctx context.Context, items []LuluQuoteItem, address printingpkg.LuluAddress, wanted string) (printingpkg.PrintQuote, error) {
	token, err := c.AccessToken(ctx)
	if err != nil {
		return printingpkg.PrintQuote{}, err
	}
	services, err := c.shippingServices(ctx, token, items, address)
	if err != nil {
		return printingpkg.PrintQuote{}, err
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
			return printingpkg.PrintQuote{}, errors.New("That delivery service is unavailable for these books and address")
		}
	}
	return c.CostQuote(ctx, token, items, address, services, level)
}

func (c *LuluConfig) CostQuote(ctx context.Context, token string, items []LuluQuoteItem, address printingpkg.LuluAddress, services []printingpkg.ShippingService, level string) (printingpkg.PrintQuote, error) {
	payload, err := json.Marshal(struct {
		Items    []LuluQuoteItem         `json:"line_items"`
		Address  printingpkg.LuluAddress `json:"shipping_address"`
		Shipping string                  `json:"shipping_option"`
	}{items, address, level})
	if err != nil {
		return printingpkg.PrintQuote{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.ApiOrigin()+"/print-job-cost-calculations/", bytes.NewReader(payload))
	if err != nil {
		return printingpkg.PrintQuote{}, err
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
		return printingpkg.PrintQuote{}, fmt.Errorf("Lulu cost calculation: %w", err)
	}
	shipping, shippingErr := printingpkg.DollarsToCents(result.Shipping.PreTax)
	total, totalErr := printingpkg.DollarsToCents(result.Total)
	if result.Currency != "USD" || shippingErr != nil || totalErr != nil || total < shipping {
		return printingpkg.PrintQuote{}, errors.New("Lulu did not return a valid USD quote")
	}
	quote := printingpkg.PrintQuote{Shipping: shipping, VendorCost: total, Destination: address.DestinationKey(), ShippingLevel: level, Services: services}
	for _, service := range services {
		if service.Level == level {
			quote.ShippingName = service.Name
			break
		}
	}
	for _, line := range result.Lines {
		cost, err := printingpkg.DollarsToCents(line.Total)
		if err != nil {
			return printingpkg.PrintQuote{}, errors.New("Lulu returned invalid per-volume costs")
		}
		quote.LineCosts = append(quote.LineCosts, cost)
	}
	return quote, nil
}

func (c *LuluConfig) cheapestShipping(ctx context.Context, token string, items []LuluQuoteItem, address printingpkg.LuluAddress) (string, error) {
	services, err := c.shippingServices(ctx, token, items, address)
	if err != nil {
		return "", err
	}
	return services[0].Level, nil
}

func (c *LuluConfig) shippingServices(ctx context.Context, token string, items []LuluQuoteItem, address printingpkg.LuluAddress) ([]printingpkg.ShippingService, error) {
	payload, err := json.Marshal(map[string]any{"currency": "USD", "line_items": items, "shipping_address": map[string]string{
		"name": address.Name, "street1": address.Street1, "street2": address.Street2, "city": address.City, "state": address.State,
		"country": address.Country, "postcode": address.Postcode, "phone_number": address.Phone,
	}})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.ApiOrigin()+"/shipping-options/", bytes.NewReader(payload))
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
	var services []printingpkg.ShippingService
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
		cost, err := printingpkg.DollarsToCents(value)
		if option.Currency != "USD" || err != nil || option.BusinessOnly {
			continue
		}
		name := option.Name
		if name == "" {
			name = option.Level
		}
		services = append(services, printingpkg.ShippingService{Level: option.Level, Name: name, Cost: cost, MinDate: option.MinDate, MaxDate: option.MaxDate})
	}
	if len(services) == 0 {
		return nil, errors.New("Lulu returned no available USD shipping service")
	}
	sort.SliceStable(services, func(i, j int) bool { return services[i].Cost < services[j].Cost })
	return services, nil
}
