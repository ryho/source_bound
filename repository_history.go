package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"strings"
	"time"
)

//go:embed web/repository-history.html
var repositoryHistoryHTML string
var repositoryHistoryTemplate = template.Must(template.New("history").Parse(repositoryHistoryHTML))

func repositoryHistoryURL(slug string) string {
	return "/prints/" + slug
}

func repositoryHistoryRedirectHTTP(w http.ResponseWriter, r *http.Request) {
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
}

func (jobs *repositoryJobs) history(ctx context.Context, slug string) (any, error) {
	rows, err := jobs.store.listRepository(ctx, slug)
	if err != nil {
		return nil, err
	}
	data := struct {
		Repository, RepositoryURL string
		Prints                    []historyPrint
	}{Repository: slug, RepositoryURL: "https://github.com/" + slug}
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		if !strings.EqualFold(r.Repository, slug) {
			continue
		}
		label := jobFromRecord(r).licenseMessage(jobs.enforceLicense)
		date := time.Unix(r.Created, 0)
		data.Prints = append(data.Prints, historyPrint{"/repositories/" + r.ID, r.Status, humanTimestamp(date), date.Format(time.RFC3339), r.SHA, r.Branch, r.Options.Mode, label, len(r.Pages)})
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
	slug, err := githubRepositorySlug(r.URL.Query().Get("repository"))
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
