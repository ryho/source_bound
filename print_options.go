package main

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
)

// Products share US Letter interiors on 60# white paper. Hardcover covers
// are prepared separately using Lulu dimensions for the exact page count.
type printOption struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Package string `json:"-"`
}

var printOptions = []printOption{
	{"standard-matte", "Paperback · matte · standard black & white", "0850X1100BWSTDPB060UW444MXX"},
	{"standard-gloss", "Paperback · gloss · standard black & white", "0850X1100BWSTDPB060UW444GXX"},
	{"hardcover-matte", "Hardcover · matte · standard black & white", "0850X1100BWSTDCW060UW444MXX"},
	{"hardcover-gloss", "Hardcover · gloss · standard black & white", "0850X1100BWSTDCW060UW444GXX"},
}

func hardcoverPackage(sku string) bool {
	return sku == printOptions[2].Package || sku == printOptions[3].Package
}

func selectedPrintOption(id string) (printOption, error) {
	if id == "" {
		return printOptions[0], nil
	}
	for _, option := range printOptions {
		if option.ID == id {
			return option, nil
		}
	}
	return printOption{}, errors.New("Choose an available printing option")
}

func supportedPrintPackage(sku string) bool {
	// Honor quotes/orders saved before the customer catalogue was simplified.
	switch sku {
	case "0850X1100BWPREPB060UW444MXX", "0850X1100BWPREPB060UW444GXX", "0850X1100FCSTDPB060UW444MXX", "0850X1100FCSTDPB060UW444GXX":
		return true
	}

	for _, option := range printOptions {
		if option.Package == sku {
			return true
		}
	}
	return false
}

func checkoutCopies(form url.Values) (int, error) {
	if form.Get("copies") == "" {
		return 1, nil
	}
	n, err := strconv.Atoi(form.Get("copies"))
	if err != nil || n < 1 || n > 10 {
		return 0, errors.New("Choose between 1 and 10 copies of each selected volume")
	}
	return n, nil
}

// Include every supplier cost (including supplier tax/fees), a per-book margin,
// and a processing reserve. At-cost pricing removes the per-book margin.
func pricePrintQuote(quote *printQuote, copies, count int, margin, reserveBPS int64) error {
	if copies < 1 || count < 1 || margin < 0 || margin > 100000 || reserveBPS < 0 || reserveBPS > 2500 || quote.vendorCost < quote.shipping || quote.vendorCost <= 0 || quote.vendorCost > 99999999 {
		return errors.New("Invalid print pricing inputs")
	}
	if quote.atCost {
		margin = 0
	}
	target := ((quote.vendorCost+margin*int64(copies*count)+30)*10000 + (10000 - reserveBPS) - 1) / (10000 - reserveBPS)
	perSet := (target - quote.shipping + int64(copies) - 1) / int64(copies)
	if perSet < int64(count) || target > 99999999 {
		return errors.New("The selected books exceed the checkout amount limit")
	}
	weights := quote.lineCosts
	if len(weights) != count {
		return errors.New("Lulu returned incomplete per-volume costs")
	}
	var totalWeight int64
	for _, weight := range weights {
		if weight <= 0 || weight > quote.vendorCost {
			return errors.New("Invalid per-volume print cost")
		}
		totalWeight += weight
	}
	quote.unitAmounts = make([]int64, count)
	remaining := perSet
	for i, weight := range weights {
		amount := max(int64(1), perSet*weight/totalWeight)
		if i == count-1 {
			amount = remaining
		}
		if amount <= 0 {
			return fmt.Errorf("Invalid price allocation for volume %d", i+1)
		}
		quote.unitAmounts[i] = amount
		remaining -= amount
	}
	quote.copies = copies
	return nil
}

func (quote printQuote) booksAmount() int64 {
	var total int64
	for _, unit := range quote.unitAmounts {
		total += unit * int64(max(1, quote.copies))
	}
	return total
}
