package store

import (
	"fmt"
	"strings"
)

// Presentment is the exact amount Stripe charged in the buyer's currency,
// in Stripe minor units. The order's accounting amounts remain in USD cents.
type Presentment struct {
	Currency string
	Amount   int64
}

func (r StoredRecord) LocalPayment() string {
	p := r.Presentment
	code := strings.ToUpper(p.Currency)
	if r.Paid <= 0 || p.Amount <= 0 || code == "USD" || len(code) != 3 || strings.Trim(code, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
		return ""
	}
	switch code {
	case "BIF", "CLP", "DJF", "GNF", "JPY", "KMF", "KRW", "MGA", "PYG", "RWF", "UGX", "VND", "VUV", "XAF", "XOF", "XPF":
		return fmt.Sprintf("%s %d", code, p.Amount)
	case "BHD", "JOD", "KWD", "OMR", "TND":
		return fmt.Sprintf("%s %d.%03d", code, p.Amount/1000, p.Amount%1000)
	default:
		return fmt.Sprintf("%s %d.%02d", code, p.Amount/100, p.Amount%100)
	}
}
