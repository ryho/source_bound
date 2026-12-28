package app

import (
	"errors"
	"strings"

	apiv1 "sourcebound/api/v1"

	printingpkg "sourcebound/internal/printing"
)

func quoteAddress(form *apiv1.PrintRequest) (printingpkg.LuluAddress, error) {
	address := printingpkg.LuluAddress{
		Name: strings.TrimSpace(form.ShippingName), Phone: strings.TrimSpace(form.ShippingPhone),
		Street1: strings.TrimSpace(form.ShippingLine1), Street2: strings.TrimSpace(form.ShippingLine2),
		City: strings.TrimSpace(form.ShippingCity), State: strings.ToUpper(strings.TrimSpace(form.ShippingState)),
		Postcode: strings.TrimSpace(form.ShippingZip), Country: strings.ToUpper(strings.TrimSpace(form.ShippingCountry)),
	}
	if address.Country == "" {
		address.Country = "US"
	}
	if !address.ValidDestination() || address.Name == "" || address.Phone == "" {
		return address, errors.New("Check the delivery country, address, and phone number.")
	}
	return address, nil
}
