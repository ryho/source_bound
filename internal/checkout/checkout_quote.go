package checkout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	printingpkg "sourcebound/internal/printing"
)

func (c *CheckoutConfig) EstimatePrintTax(ctx context.Context, quote printingpkg.PrintQuote, address printingpkg.LuluAddress) (int64, error) {
	if c.TaxCode == "" {
		return 0, nil
	}
	values := url.Values{}
	values.Set("currency", "usd")
	values.Set("customer_details[address_source]", "shipping")
	for k, v := range map[string]string{"line1": address.Street1, "line2": address.Street2, "city": address.City, "state": address.State, "postal_code": address.Postcode, "country": address.Country} {
		values.Set("customer_details[address]["+k+"]", v)
	}
	for i, unit := range quote.UnitAmounts {
		prefix := fmt.Sprintf("line_items[%d]", i)
		values.Set(prefix+"[amount]", strconv.FormatInt(unit*int64(quote.Copies), 10))
		values.Set(prefix+"[quantity]", strconv.Itoa(quote.Copies))
		values.Set(prefix+"[reference]", strconv.Itoa(i))
		values.Set(prefix+"[tax_code]", c.TaxCode)
		values.Set(prefix+"[tax_behavior]", "exclusive")
	}
	values.Set("shipping_cost[amount]", strconv.FormatInt(quote.Shipping, 10))
	values.Set("shipping_cost[tax_code]", "txcd_92010001")
	values.Set("shipping_cost[tax_behavior]", "exclusive")
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.stripe.com/v1/tax/calculations", strings.NewReader(values.Encode()))
	if err != nil {
		return 0, err
	}
	request.SetBasicAuth(c.Key, "")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := c.Client.Do(request)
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
	if result.Currency != "usd" || result.Tax < 0 || result.Total != quote.BooksAmount()+quote.Shipping+result.Tax {
		return 0, errors.New("Stripe returned inconsistent tax totals")
	}
	return result.Tax, nil
}
