package printing

import (
	"testing"

	apiv1 "sourcebound/api/v1"
)

func TestPrintPricesCoverSupplierAndProcessing(t *testing.T) {
	for _, copies := range []int{1, 2, 10} {
		for _, costs := range [][]int64{{3400}, {3400, 1800}, {100, 1600, 4000}} {
			vendor := int64(731 + 155)
			for _, cost := range costs {
				vendor += cost * int64(copies)
			}
			q := PrintQuote{Shipping: 731, VendorCost: vendor, LineCosts: costs}
			if err := PricePrintQuote(&q, copies, len(costs), 500, 500); err != nil {
				t.Fatal(err)
			}
			pretax := q.BooksAmount() + q.Shipping
			// Even processing a hypothetical 15% customer tax at 3.5% + 30c
			// must leave the complete supplier cost and configured book margin.
			processing := (pretax*115*35+99999)/100000 + 30
			if pretax-processing < vendor+int64(copies*len(costs))*500 {
				t.Fatalf("underpriced: supplier=%d copies=%d pretax=%d", vendor, copies, pretax)
			}
			if len(q.UnitAmounts) != len(costs) {
				t.Fatal("missing per-volume prices")
			}
			for _, unit := range q.UnitAmounts {
				if unit <= 0 {
					t.Fatal("non-positive book price")
				}
			}
		}
	}
	bad := PrintQuote{Shipping: 100, VendorCost: 1000, LineCosts: []int64{}}
	if err := PricePrintQuote(&bad, 1, 1, 500, 500); err == nil {
		t.Fatal("incomplete supplier costs accepted")
	}
	if _, err := SelectedPrintOption("arbitrary-sku"); err == nil {
		t.Fatal("arbitrary SKU accepted")
	}
	if _, err := CheckoutCopies(&apiv1.PrintRequest{Copies: "-1"}); err == nil {
		t.Fatal("negative copies accepted")
	}
}

func TestAtCostPrintQuoteIncludesProcessingWithoutMargin(t *testing.T) {
	for _, copies := range []int{1, 3, 10} {
		quote := PrintQuote{AtCost: true, Shipping: 499, VendorCost: 3051, LineCosts: []int64{1200, 1300}}
		if err := PricePrintQuote(&quote, copies, 2, 500, 290); err != nil {
			t.Fatal(err)
		}
		// ceil(($30.51 + $0.30) / 0.971) = $31.74 before copy rounding.
		if difference := quote.BooksAmount() + quote.Shipping - 3174; difference < 0 || difference >= int64(copies) {
			t.Fatalf("%d copies: unexpected price difference of %d cents", copies, difference)
		}
	}
}
