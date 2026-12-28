package checkout

import (
	"net/http"
	"testing"

	printingpkg "sourcebound/internal/printing"
	snapshotpkg "sourcebound/internal/snapshot"
	"sourcebound/internal/testutil"
)

func TestInternationalCheckout(t *testing.T) {
	address := printingpkg.LuluAddress{Country: "GB", City: "London", Street1: "1 Great George Street", Postcode: "SW1P 3AA"}
	if !address.ValidDestination() {
		t.Fatal("rejected UK address without a state")
	}
	changed := address
	changed.Postcode = "SW1P 3AB"
	if changed.DestinationKey() == address.DestinationKey() {
		t.Fatal("lost part of the postcode")
	}
	changed = address
	changed.Country = "US"
	if changed.ValidDestination() || changed.DestinationKey() == address.DestinationKey() {
		t.Fatal("US validation or country binding failed")
	}
	changed.Country = "RU"
	if changed.ValidDestination() {
		t.Fatal("accepted unavailable country")
	}
	config := CheckoutConfig{TaxCode: "txcd_35010000", Origin: "https://usesourcebound.com", Client: &http.Client{Transport: testutil.RoundTripper(func(r *http.Request) (*http.Response, error) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		switch r.URL.Path {
		case "/v1/customers":
			if r.Form.Get("shipping[address][country]") != "GB" || r.Form.Get("shipping[address][postal_code]") != address.Postcode {
				t.Fatal("wrong customer address")
			}
			return testutil.JSONResponse(200, `{"id":"cus_test"}`), nil
		case "/v1/checkout/sessions":
			if r.Form.Get("adaptive_pricing[enabled]") != "true" || r.Form.Get("automatic_tax[enabled]") != "true" || r.Form.Get("line_items[0][price_data][product_data][tax_code]") != "txcd_35010000" || r.Form.Get("shipping_options[0][shipping_rate_data][tax_code]") != "txcd_92010001" {
				t.Fatal("missing adaptive pricing or tax settings")
			}
			if r.Form.Get("shipping_address_collection[allowed_countries][0]") != "GB" || r.Form.Get("line_items[0][price_data][currency]") != "usd" || r.Form.Get("shipping_options[0][shipping_rate_data][fixed_amount][currency]") != "usd" {
				t.Fatal("wrong checkout country or currency")
			}
			return testutil.JSONResponse(200, `{"id":"cs_test_example","url":"https://checkout.stripe.com/example"}`), nil
		default:
			t.Fatal("unexpected request")
			return nil, nil
		}
	})}}
	quote := printingpkg.PrintQuote{Address: address, Destination: address.DestinationKey(), UnitAmounts: []int64{2000}, Shipping: 522, Copies: 1}
	if _, err := config.CreateSession(t.Context(), snapshotpkg.Job{Id: "book", Repository: "owner/project"}, "order", "token", []int{1}, quote); err != nil {
		t.Fatal(err)
	}
}
