package snapshot

import (
	storepkg "sourcebound/internal/store"
)

type Service struct {
	Store     *storepkg.DynamoStore
	Artifacts storepkg.ArtifactStorage
}
