package app

import (
	"context"
	"net/http"
	"strings"
	"time"

	apiv1 "sourcebound/api/v1"
	bookpkg "sourcebound/internal/book"
	coverpkg "sourcebound/internal/cover"
	snapshotpkg "sourcebound/internal/snapshot"
	sourcepkg "sourcebound/internal/source"
)

func (jobs *application) history(ctx context.Context, slug string) (*apiv1.RepositoryHistory, error) {
	rows, err := jobs.store.ListRepository(ctx, slug)
	if err != nil {
		return nil, err
	}
	data := &apiv1.RepositoryHistory{Repository: slug, RepositoryUrl: sourcepkg.RepositorySourceURL(slug), DefaultCoverColor: coverpkg.ProjectCoverColor(slug)}
	var newest *snapshotpkg.Job
	highlighted := false
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		if _, archive := sourcepkg.ZipSource(slug); (archive && r.Repository != slug) || (!archive && !strings.EqualFold(r.Repository, slug)) {
			continue
		}
		job := snapshotpkg.JobFromRecord(r)
		if newest == nil {
			newest = &job
		}
		if data.RepositoryDescription == nil && r.RepositoryDescription != nil {
			data.RepositoryDescription = r.RepositoryDescription
		}
		// Only include the ornament for the edition highlighted on the repository page.
		var preview *apiv1.CoverPreview
		if !highlighted && job.Status == "ready" && job.CanDistribute(jobs.enforceLicense) {
			highlighted = true
			preview = job.FrontCover()
		}
		date := time.Unix(r.Created, 0)
		data.Prints = append(data.Prints, &apiv1.HistoryPrint{
			Url: snapshotpkg.SnapshotPageURL(r.ID), Status: r.Status, CoverPreview: preview,
			Date: bookpkg.HumanTimestamp(date), Timestamp: date.Format(time.RFC3339),
			Sha: r.SHA, Branch: r.Branch, Edition: r.Options.Mode, CoverColor: r.Options.CoverColor, Volumes: int32(len(r.PrintPages)),
			LicenseLabel:          job.LicenseMessage(jobs.enforceLicense),
			LicenseReviewRequired: r.Status == "ready" && !job.CanDistribute(jobs.enforceLicense),
		})
	}
	if data.RepositoryDescription == nil && newest != nil {
		description := jobs.snapshotDescription(ctx, *newest)
		data.RepositoryDescription = &description
	}
	return data, nil
}

func (jobs *application) repositoryHistoryDataHTTP(w http.ResponseWriter, r *http.Request) {
	slug, err := sourcepkg.RepositorySource(r.URL.Query().Get("repository"))
	if err != nil {
		writeAPIError(w, 400, "invalid repository")
		return
	}
	data, err := jobs.history(r.Context(), slug)
	if err != nil {
		writeJobError(w, err)
		return
	}

	writeFrontendJSON(w, data)
}
