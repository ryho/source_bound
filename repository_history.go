package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

//go:embed web/repository-history.html
var repositoryHistoryHTML string
var repositoryHistoryTemplate = template.Must(template.New("history").Parse(repositoryHistoryHTML))

func repositoryHistoryURL(slug string) string {
	return "/prints/" + slug
}

func snapshotHistoryURL(source string) string {
	if isZipSource(source) {
		return "/repository.html?" + url.Values{"url": {source}}.Encode()
	}
	return repositoryHistoryURL(source)
}

func repositoryHistoryRedirectHTTP(w http.ResponseWriter, r *http.Request) {
	if archive, ok := zipSource(r.URL.Query().Get("url")); ok {
		http.Redirect(w, r, "/repository.html?"+url.Values{"url": {archive}}.Encode(), http.StatusSeeOther)
		return
	}
	slug, err := githubRepositorySlug(r.URL.Query().Get("url"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, repositoryHistoryURL(slug), http.StatusSeeOther)
}

type historyPrint struct {
	URL, Status, Date, Timestamp, SHA, Branch, Edition, LicenseLabel string
	Volumes                                                          int
	LicenseReviewRequired                                            bool
}

func (jobs *repositoryJobs) history(ctx context.Context, slug string) (any, error) {
	rows, err := jobs.store.listRepository(ctx, slug)
	if err != nil {
		return nil, err
	}
	data := struct {
		Repository, RepositoryURL string
		Prints                    []historyPrint
	}{Repository: slug, RepositoryURL: repositorySourceURL(slug)}
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		if _, archive := zipSource(slug); (archive && r.Repository != slug) || (!archive && !strings.EqualFold(r.Repository, slug)) {
			continue
		}
		job := jobFromRecord(r)
		date := time.Unix(r.Created, 0)
		data.Prints = append(data.Prints, historyPrint{
			URL: snapshotPageURL(r.ID), Status: r.Status,
			Date: humanTimestamp(date), Timestamp: date.Format(time.RFC3339),
			SHA: r.SHA, Branch: r.Branch, Edition: r.Options.Mode, Volumes: len(r.Pages),
			LicenseLabel:          job.licenseMessage(jobs.enforceLicense),
			LicenseReviewRequired: r.Status == "ready" && !job.canDistribute(jobs.enforceLicense),
		})
	}
	return data, nil
}
func (jobs *repositoryJobs) repositoryHistoryHTTP(w http.ResponseWriter, r *http.Request) {
	slug, err := githubRepositorySlug("https://github.com/" + r.PathValue("owner") + "/" + r.PathValue("name"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	data, err := jobs.history(r.Context(), slug)
	if err != nil {
		writeJobError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := repositoryHistoryTemplate.Execute(w, data); err != nil {
		log.Printf("history: %v", err)
	}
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
