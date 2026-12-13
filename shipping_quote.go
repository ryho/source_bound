package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode"
)

type printQuote struct {
	shipping, vendorCost int64
	destination          string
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
		err := jobs.db.QueryRowContext(ctx, `
			SELECT pages, package_id FROM repository_print_files WHERE repository_id = ? AND number = ? AND package_id = ?`,
			job.id, number, jobs.checkout.lulu.packageID).Scan(&item.Pages, &item.PackageID)
		if err != nil {
			return printQuote{}, err
		}
		items = append(items, item)
	}
	return jobs.checkout.lulu.quote(ctx, items, address)
}

func (c *luluConfig) quote(ctx context.Context, items []luluQuoteItem, address luluAddress) (printQuote, error) {
	token, err := c.accessToken(ctx)
	if err != nil {
		return printQuote{}, err
	}
	payload, err := json.Marshal(struct {
		Items    []luluQuoteItem `json:"line_items"`
		Address  luluAddress     `json:"shipping_address"`
		Shipping string          `json:"shipping_option"`
	}{items, address, luluShippingLevel})
	if err != nil {
		return printQuote{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, luluSandbox+"/print-job-cost-calculations/", bytes.NewReader(payload))
	if err != nil {
		return printQuote{}, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	var result struct {
		Currency string `json:"currency"`
		Total    string `json:"total_cost_incl_tax"`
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
	return printQuote{shipping: shipping, vendorCost: total, destination: address.destinationKey()}, nil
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

func (q printQuote) storedVendorCost() sql.NullInt64 {
	return sql.NullInt64{Int64: q.vendorCost, Valid: q.destination != ""}
}
