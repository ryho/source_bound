package app

import (
	"net/http"
	"os"

	checkoutpkg "sourcebound/internal/checkout"
	fulfillmentpkg "sourcebound/internal/fulfillment"
	snapshotpkg "sourcebound/internal/snapshot"
	storepkg "sourcebound/internal/store"
)

type application struct {
	featuredCovers featuredCoverCache
	store          *storepkg.DynamoStore
	artifacts      storepkg.ArtifactStorage
	github         *http.Client
	checkout       *checkoutpkg.CheckoutConfig
	adminPassword  string
	enforceLicense bool
}

func (jobs *application) snapshots() *snapshotpkg.Service {
	return &snapshotpkg.Service{Store: jobs.store, Artifacts: jobs.artifacts}
}

func (jobs *application) fulfillment() *fulfillmentpkg.Service {
	var lulu *fulfillmentpkg.LuluConfig
	if jobs.checkout != nil {
		lulu = jobs.checkout.Lulu
	}
	service := &fulfillmentpkg.Service{Store: jobs.store, Artifacts: jobs.artifacts, Lulu: lulu, EnforceLicense: jobs.enforceLicense}
	if jobs.checkout != nil && jobs.checkout.Live {
		service.OrderEmailFrom = os.Getenv("SOURCEBOUND_ORDER_EMAIL_FROM")
		service.PublicURL = jobs.checkout.Origin
	}
	return service
}

func (jobs *application) checkoutService() *checkoutpkg.Service {
	return &checkoutpkg.Service{Store: jobs.store, Config: jobs.checkout, Fulfillment: jobs.fulfillment()}
}
