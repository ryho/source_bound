package fulfillment

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	printingpkg "sourcebound/internal/printing"
)

func (job LuluJobStatus) shipments() []printingpkg.Shipment {
	var shipments []printingpkg.Shipment
	for _, item := range job.Status.LineItems {
		if item.Name != "SHIPPED" {
			continue
		}
		var details struct {
			Carrier string   `json:"carrier_name"`
			Number  string   `json:"tracking_id"`
			URLs    []string `json:"tracking_urls"`
		}
		if json.Unmarshal(item.Messages, &details) != nil {
			continue
		}
		number := strings.TrimSpace(details.Number)
		var links []string
		for _, raw := range details.URLs {
			u, err := url.Parse(strings.TrimSpace(raw))
			if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.Contains(raw, "\\") {
				continue
			}
			if !slices.Contains(links, u.String()) {
				links = append(links, u.String())
			}
		}
		if number == "" && len(links) == 0 {
			continue
		}
		// Several volumes can travel in the same package.
		index := slices.IndexFunc(shipments, func(s printingpkg.Shipment) bool {
			if number != "" {
				return s.TrackingNumber == number
			}
			return s.TrackingNumber == "" && slices.Equal(s.TrackingURLs, links)
		})
		if index < 0 {
			shipments = append(shipments, printingpkg.Shipment{Carrier: strings.TrimSpace(details.Carrier), TrackingNumber: number, TrackingURLs: links})
			continue
		}
		for _, link := range links {
			if !slices.Contains(shipments[index].TrackingURLs, link) {
				shipments[index].TrackingURLs = append(shipments[index].TrackingURLs, link)
			}
		}
	}
	return shipments
}
