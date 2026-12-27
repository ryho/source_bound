package fulfillment

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	coverpkg "sourcebound/internal/cover"
	printingpkg "sourcebound/internal/printing"
)

func TestQuoteAndFulfillmentUseAvailableShipping(t *testing.T) {
	address := printingpkg.LuluAddress{Name: "Sandbox Test", Street1: "Test Street", City: "Atlanta", State: "GA", Postcode: "30309", Country: "US", Phone: "+15555550100", Email: "sandbox@example.com"}
	options := `[{"level":"GROUND","currency":"USD","cost_excl_tax":"20.00"},{"level":"GROUND_HD","currency":"USD","cost_excl_tax":12.34},{"level":"MAIL","currency":"EUR","cost_excl_tax":"1.00"},{"level":"GROUND_BUS","currency":"USD","cost_excl_tax":1.50,"business_only":true}]`
	submitted := false
	c := LuluConfig{Client: &http.Client{Transport: quoteTransport(func(r *http.Request) (*http.Response, error) {
		status, body := 200, `{"access_token":"test"}`
		switch r.URL.Path {
		case "/shipping-options/":
			var request struct {
				Address map[string]string `json:"shipping_address"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Fatal(err)
			}
			if request.Address["country"] != "US" || request.Address["state"] != "GA" {
				t.Fatal("shipping-options address schema incorrect")
			}
			body = options
		case "/print-job-cost-calculations/":
			var request struct {
				Level string `json:"shipping_option"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Fatal(err)
			}
			if request.Level != "GROUND_HD" {
				t.Fatalf("quoted unavailable/expensive service: %s", request.Level)
			}
			status, body = 201, `{"currency":"USD","total_cost_incl_tax":"30.00","shipping_cost":{"total_cost_excl_tax":"12.34"}}`
		case "/print-jobs/":
			var job LuluPrintJob
			if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
				t.Fatal(err)
			}
			if job.ShippingLevel != "GROUND_HD" {
				t.Fatalf("fulfillment did not preserve quoted service: %s", job.ShippingLevel)
			}
			submitted = true
			status, body = 201, `{"id":12345}`
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}}
	quote, err := c.Quote(context.Background(), []LuluQuoteItem{{PackageID: coverpkg.PaperbackPackage, Pages: 800, Quantity: 5}}, address)
	if err != nil || quote.Shipping != 1234 || quote.ShippingLevel != "GROUND_HD" {
		t.Fatalf("quote: %+v %v", quote, err)
	}
	if _, err := c.Submit(context.Background(), "test-order", []LuluLineItem{{Title: "Test book", Quantity: 1}}, address, quote.ShippingLevel); err != nil {
		t.Fatal(err)
	}
	if !submitted {
		t.Fatal("print job not submitted")
	}
	options = `[{"level":"MAIL","currency":"EUR","cost_excl_tax":"1.00"}]`
	if _, err := c.Quote(context.Background(), nil, address); err == nil {
		t.Fatal("unavailable USD shipping accepted")
	}
}

type quoteTransport func(*http.Request) (*http.Response, error)

func (f quoteTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
