package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

type historyPrint struct {
	CoverPreview                                                                 *coverPreview `json:",omitempty"`
	URL, Status, Date, Timestamp, SHA, Branch, Edition, CoverColor, LicenseLabel string
	Volumes                                                                      int
	LicenseReviewRequired                                                        bool
}

func (jobs *repositoryJobs) history(ctx context.Context, slug string) (any, error) {
	rows, err := jobs.store.listRepository(ctx, slug)
	if err != nil {
		return nil, err
	}
	data := struct {
		Repository, RepositoryURL, DefaultCoverColor string
		Prints                                       []historyPrint
	}{Repository: slug, RepositoryURL: repositorySourceURL(slug), DefaultCoverColor: projectCoverColor(slug)}
	highlighted := false
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		if _, archive := zipSource(slug); (archive && r.Repository != slug) || (!archive && !strings.EqualFold(r.Repository, slug)) {
			continue
		}
		job := jobFromRecord(r)
		// Only include the ornament for the edition highlighted on the repository page.
		var preview *coverPreview
		if !highlighted && job.status == "ready" && job.canDistribute(jobs.enforceLicense) {
			highlighted = true
			preview = job.frontCover()
		}
		date := time.Unix(r.Created, 0)
		data.Prints = append(data.Prints, historyPrint{
			URL: snapshotPageURL(r.ID), Status: r.Status, CoverPreview: preview,
			Date: humanTimestamp(date), Timestamp: date.Format(time.RFC3339),
			SHA: r.SHA, Branch: r.Branch, Edition: r.Options.Mode, CoverColor: r.Options.CoverColor, Volumes: len(r.PrintPages),
			LicenseLabel:          job.licenseMessage(jobs.enforceLicense),
			LicenseReviewRequired: r.Status == "ready" && !job.canDistribute(jobs.enforceLicense),
		})
	}
	return data, nil
}
func (jobs *repositoryJobs) repositoryHistoryDataHTTP(w http.ResponseWriter, r *http.Request) {
	slug, err := repositorySource(r.URL.Query().Get("repository"))
	if err != nil {
		writeAPIError(w, 400, "invalid repository")
		return
	}
	data, err := jobs.history(r.Context(), slug)
	if err != nil {
		writeJobError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(data)
}
