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
		Postcode: strings.TrimSpace(form.ShippingZip), Country: "US",
	}
	if !address.ValidDestination() || address.Name == "" || address.Phone == "" {
		return address, errors.New("Enter a complete US shipping address and phone number.")
	}
	return address, nil
}
