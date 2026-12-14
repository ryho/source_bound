package main

import (
	"net/url"
	"testing"
)

func TestPrintPricesCoverSupplierAndProcessing(t *testing.T) {
	for _, copies := range []int{1, 2, 10} {
		for _, costs := range [][]int64{{3400}, {3400, 1800}, {100, 1600, 4000}} {
			vendor := int64(731 + 155)
			for _, cost := range costs {
				vendor += cost * int64(copies)
			}
			q := printQuote{shipping: 731, vendorCost: vendor, lineCosts: costs}
			if err := pricePrintQuote(&q, copies, len(costs), 500, 500); err != nil {
				t.Fatal(err)
			}
			pretax := q.booksAmount() + q.shipping
			// Even processing a hypothetical 15% customer tax at 3.5% + 30c
			// must leave the complete supplier cost and configured book margin.
			processing := (pretax*115*35+99999)/100000 + 30
			if pretax-processing < vendor+int64(copies*len(costs))*500 {
				t.Fatalf("underpriced: supplier=%d copies=%d pretax=%d", vendor, copies, pretax)
			}
			if len(q.unitAmounts) != len(costs) {
				t.Fatal("missing per-volume prices")
			}
			for _, unit := range q.unitAmounts {
				if unit <= 0 {
					t.Fatal("non-positive book price")
				}
			}
		}
	}
	bad := printQuote{shipping: 100, vendorCost: 1000, lineCosts: []int64{}}
	if err := pricePrintQuote(&bad, 1, 1, 500, 500); err == nil {
		t.Fatal("incomplete supplier costs accepted")
	}
	if _, err := selectedPrintOption("arbitrary-sku"); err == nil {
		t.Fatal("arbitrary SKU accepted")
	}
	if _, err := checkoutCopies(url.Values{"copies": {"-1"}}); err == nil {
		t.Fatal("negative copies accepted")
	}
}
