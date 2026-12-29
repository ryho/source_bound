package app

import (
	"context"
	"log"
	"net/http"
	"time"

	apiv1 "sourcebound/api/v1"
	snapshotpkg "sourcebound/internal/snapshot"
	sourcepkg "sourcebound/internal/source"
	storepkg "sourcebound/internal/store"
)

func (jobs *application) repositoryAboutHTTP(w http.ResponseWriter, r *http.Request) {
	slug, err := sourcepkg.GithubRepositorySlug(r.URL.Query().Get("url"))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var metadata apiv1.RepositoryAbout
	if err := sourcepkg.ReadGitHubJSON(ctx, jobs.github, slug, &metadata); err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeProtoJSON(w, http.StatusOK, &metadata)
}

// Older snapshots may predate saved descriptions. Cache a successful lookup,
// including an empty description, so subsequent views only read the snapshot.
func (jobs *application) snapshotDescription(ctx context.Context, job snapshotpkg.Job) string {
	if job.RepositoryDescription != nil {
		return *job.RepositoryDescription
	}
	if jobs.github == nil || sourcepkg.IsZipSource(job.Repository) {
		return ""
	}
	slug, err := sourcepkg.GithubRepositorySlug(sourcepkg.RepositorySourceURL(job.Repository))
	if err != nil {
		return ""
	}
	lookup, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var about apiv1.RepositoryAbout
	if err := sourcepkg.ReadGitHubJSON(lookup, jobs.github, slug, &about); err != nil {
		return ""
	}
	description := about.Description
	err = jobs.store.Update(ctx, "snapshot", job.Id, func(record *storepkg.StoredRecord) error {
		if record.RepositoryDescription == nil {
			record.RepositoryDescription = &description
		} else {
			description = *record.RepositoryDescription
		}
		return nil
	})
	if err != nil {
		log.Printf("cache description for snapshot %s: %v", job.Id, err)
	}
	return description
}
