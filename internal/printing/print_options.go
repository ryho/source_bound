package printing

import (
	"errors"
	"fmt"
	"strconv"

	apiv1 "sourcebound/api/v1"
)

// Products share US Letter interiors on 60# white paper. Hardcover covers
// are prepared separately using Lulu dimensions for the exact page count.
type PrintOption struct {
	ID      string
	Label   string
	Package string
}

var PrintOptions = []PrintOption{
	{"standard-matte", "Paperback · Matte · Standard Black & White", "0850X1100BWSTDPB060UW444MXX"},
	{"standard-gloss", "Paperback · Gloss · Standard Black & White", "0850X1100BWSTDPB060UW444GXX"},
	{"hardcover-matte", "Hardcover · Matte · Standard Black & White", "0850X1100BWSTDCW060UW444MXX"},
	{"hardcover-gloss", "Hardcover · Gloss · Standard Black & White", "0850X1100BWSTDCW060UW444GXX"},
}

func HardcoverPackage(sku string) bool {
	return sku == PrintOptions[2].Package || sku == PrintOptions[3].Package
}

func SelectedPrintOption(id string) (PrintOption, error) {
	if id == "" {
		return PrintOptions[0], nil
	}
	for _, option := range PrintOptions {
		if option.ID == id {
			return option, nil
		}
	}
	return PrintOption{}, errors.New("Choose an available printing option")
}

func SupportedPrintPackage(sku string) bool {
	// Honor quotes/orders saved before the customer catalogue was simplified.
	switch sku {
	case "0850X1100BWPREPB060UW444MXX", "0850X1100BWPREPB060UW444GXX", "0850X1100FCSTDPB060UW444MXX", "0850X1100FCSTDPB060UW444GXX":
		return true
	}

	for _, option := range PrintOptions {
		if option.Package == sku {
			return true
		}
	}
	return false
}

func CheckoutCopies(form *apiv1.PrintRequest) (int, error) {
	if form.Copies == "" {
		return 1, nil
	}
	n, err := strconv.Atoi(form.Copies)
	if err != nil || n < 1 || n > 10 {
		return 0, errors.New("Choose between 1 and 10 copies of each selected volume")
	}
	return n, nil
}

// Include every supplier cost (including supplier tax/fees), a per-book margin,
// and a processing reserve. At-cost pricing removes the per-book margin.
func PricePrintQuote(quote *PrintQuote, copies, count int, margin, reserveBPS int64) error {
	if copies < 1 || count < 1 || margin < 0 || margin > 100000 || reserveBPS < 0 || reserveBPS > 2500 || quote.VendorCost < quote.Shipping || quote.VendorCost <= 0 || quote.VendorCost > 99999999 {
		return errors.New("Invalid print pricing inputs")
	}
	if quote.AtCost {
		margin = 0
	}
	target := ((quote.VendorCost+margin*int64(copies*count)+30)*10000 + (10000 - reserveBPS) - 1) / (10000 - reserveBPS)
	perSet := (target - quote.Shipping + int64(copies) - 1) / int64(copies)
	if perSet < int64(count) || target > 99999999 {
		return errors.New("The selected books exceed the checkout amount limit")
	}
	weights := quote.LineCosts
	if len(weights) != count {
		return errors.New("Lulu returned incomplete per-volume costs")
	}
	var totalWeight int64
	for _, weight := range weights {
		if weight <= 0 || weight > quote.VendorCost {
			return errors.New("Invalid per-volume print cost")
		}
		totalWeight += weight
	}
	quote.UnitAmounts = make([]int64, count)
	remaining := perSet
	for i, weight := range weights {
		amount := max(int64(1), perSet*weight/totalWeight)
		if i == count-1 {
			amount = remaining
		}
		if amount <= 0 {
			return fmt.Errorf("Invalid price allocation for volume %d", i+1)
		}
		quote.UnitAmounts[i] = amount
		remaining -= amount
	}
	quote.Copies = copies
	return nil
}

func (quote PrintQuote) BooksAmount() int64 {
	var total int64
	for _, unit := range quote.UnitAmounts {
		total += unit * int64(max(1, quote.Copies))
	}
	return total
}
