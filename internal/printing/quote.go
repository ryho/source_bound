package printing

import (
	"errors"
	"strconv"
	"strings"
)

type Shipment struct {
	Carrier        string
	TrackingNumber string
	TrackingURLs   []string
}

type PrintQuote struct {
	Shipping, VendorCost   int64
	Destination            string
	ShippingLevel          string
	LineCosts, UnitAmounts []int64
	LinePages              []int
	ShippingName           string
	Copies                 int
	OptionLabel            string
	Services               []ShippingService
	Address                LuluAddress
	Choices                []QuotedShipping
	SessionExpires         int64
	AtCost                 bool
}

type ShippingService struct {
	Level   string
	Name    string
	Cost    int64
	MinDate string
	MaxDate string
}

func DollarsToCents(value string) (int64, error) {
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
