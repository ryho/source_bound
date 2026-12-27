package fulfillment

import (
	snapshotpkg "sourcebound/internal/snapshot"
	storepkg "sourcebound/internal/store"
)

type Service struct {
	Store                     *storepkg.DynamoStore
	OrderEmailFrom, PublicURL string
	Artifacts                 storepkg.ArtifactStorage
	Lulu                      *LuluConfig
	EnforceLicense            bool
}

func (jobs *Service) snapshots() *snapshotpkg.Service {
	return &snapshotpkg.Service{Store: jobs.Store, Artifacts: jobs.Artifacts}
}
