package printing

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"unicode"
)

// quotedShipping keeps the exact vendor cost for each selectable service.
type QuotedShipping struct {
	Level, Name, StripeRate string
	Shipping, VendorCost    int64
}

func (a LuluAddress) ValidDestination() bool {
	zip, suffix, extra := strings.Cut(a.Postcode, "-")
	return a.Country == "US" && len(a.State) == 2 && strings.Trim(a.State, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" &&
		len(zip) == 5 && strings.Trim(zip, "0123456789") == "" &&
		(!extra || (len(suffix) == 4 && strings.Trim(suffix, "0123456789") == "")) &&
		a.Street1 != "" && a.City != ""
}

func (a LuluAddress) Complete() bool {
	return a.ValidDestination() && a.Name != "" && a.Phone != "" && a.Email != ""
}

func (a LuluAddress) DestinationKey() string {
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
