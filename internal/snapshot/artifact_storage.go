package snapshot

import (
	"context"
	"errors"
	"fmt"

	bookpkg "sourcebound/internal/book"
	storepkg "sourcebound/internal/store"
)

func (jobs *Service) UploadArtifacts(ctx context.Context, prefix string, volumes []bookpkg.RepositoryVolume) error {
	for i, volume := range volumes {
		for _, file := range []struct {
			name string
			data []byte
		}{{"interior", volume.PrintInterior}, {"cover", volume.PrintCover}} {
			if err := jobs.Artifacts.Put(ctx, storepkg.ArtifactKey(prefix, i+1, file.name), file.data); err != nil {
				return fmt.Errorf("upload volume %d %s: %w", i+1, file.name, err)
			}
		}
	}
	return nil
}

func (jobs *Service) ReadArtifact(ctx context.Context, prefix string, number int, name string, inline []byte) ([]byte, error) {
	if prefix == "" {
		return inline, nil
	}
	if jobs.Artifacts == nil {
		return nil, errors.New("S3 storage must be configured to open this PDF")
	}
	return jobs.Artifacts.Get(ctx, storepkg.ArtifactKey(prefix, number, name))
}
