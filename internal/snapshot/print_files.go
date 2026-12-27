package snapshot

import (
	"context"
	"fmt"

	storepkg "sourcebound/internal/store"
)

func PrintFilePath(snapshot string, number int) string {
	return fmt.Sprintf("/repositories/%s/print-files/%d", snapshot, number)
}

func (jobs *Service) RepositoryPrintFile(ctx context.Context, id string, number int, cover bool) (string, []byte, error) {
	column := "interior"
	if cover {
		column = "cover"
	}
	r, err := jobs.Store.Get(ctx, "snapshot", id)
	if err != nil {
		return "", nil, err
	}
	if r.Status != "ready" || number < 1 || number > len(r.PrintPages) {
		return "", nil, storepkg.ErrNotFound
	}
	data, err := jobs.ReadArtifact(ctx, r.Prefix, number, column, nil)
	return r.Repository, data, err
}
