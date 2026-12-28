package printing

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// quotedShipping keeps the exact vendor cost for each selectable service.
type QuotedShipping struct {
	Level, Name, StripeRate string
	Shipping, VendorCost    int64
}

// ISO country codes for Lulu destinations that can be offered in Stripe
// Checkout. A destination must also return a usable live shipping quote.
// https://help.lulu.com/en/support/solutions/articles/64000255307-shipping-faq
var shippingCountries = strings.Fields(`
AD AE AF AG AI AL AM AO AR AT AU AW AX AZ
BA BB BD BE BF BG BH BI BJ BL BM BN BO BQ BR BS BT BW BZ
CA CD CG CH CI CK CL CM CN CO CR CV CW CY CZ
DE DJ DK DM DO DZ EC EE EG EH ER ES ET FI FJ FO FR
GA GB GD GE GF GG GH GI GL GM GN GP GR GT GU GY
HK HN HR HT HU ID IE IL IM IN IO IQ IS IT JE JM JO JP
KE KG KH KN KR KW KY KZ LA LB LC LI LK LR LS LT LU LV LY
MA MC MD ME MF MG MK ML MN MO MQ MR MS MT MU MV MW MX MY MZ
NA NC NE NG NI NL NO NP NZ OM PA PE PF PG PH PK PL PN PR PS PT PY
QA RE RO RS RW SA SC SE SG SI SK SM SN SR SV SX SZ
TC TD TG TH TL TN TO TR TT TW TZ UG US UY UZ VA VC VG VN VU WF WS XK YT ZA ZM ZW
`)

func ShippingCountries() []string { return slices.Clone(shippingCountries) }

func SupportsShippingCountry(code string) bool {
	return slices.Contains(shippingCountries, code)
}

func (a LuluAddress) ValidDestination() bool {
	if !SupportsShippingCountry(a.Country) || a.Street1 == "" || a.City == "" {
		return false
	}
	if a.Country != "US" {
		switch a.Country {
		case "CA", "AU", "BR", "IN", "MX", "CN", "JP":
			return a.State != "" && a.Postcode != ""
		case "GB":
			return a.Postcode != ""
		default:
			return true
		}
	}
	zip, suffix, extra := strings.Cut(a.Postcode, "-")
	return len(a.State) == 2 && strings.Trim(a.State, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") == "" &&
		len(zip) == 5 && strings.Trim(zip, "0123456789") == "" &&
		(!extra || (len(suffix) == 4 && strings.Trim(suffix, "0123456789") == ""))
}

func (a LuluAddress) Complete() bool {
	return a.ValidDestination() && a.Name != "" && a.Phone != "" && a.Email != ""
}

func (a LuluAddress) DestinationKey() string {
	zip := a.Postcode
	if a.Country == "US" {
		zip, _, _ = strings.Cut(zip, "-")
	}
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
