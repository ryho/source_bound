package main

import (
	_ "embed"
	"encoding/json"
	"html/template"
	"log"
	"net/http"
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

func (jobs *repositoryJobs) repositoryHistoryHTTP(w http.ResponseWriter, r *http.Request) {
	repositoryURL := "https://github.com/" + r.PathValue("owner") + "/" + r.PathValue("name")
	slug, err := githubRepositorySlug(repositoryURL)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	rows, err := jobs.db.QueryContext(r.Context(), `
		SELECT id, status, created_at, commit_sha, branch, edition_options, license_assessment, license_reviewed_at IS NOT NULL,
		       (SELECT count(*) FROM repository_volumes WHERE repository_id = repository_jobs.id)
		FROM repository_jobs WHERE lower(repository) = lower(?)
		ORDER BY created_at DESC, rowid DESC`, slug)
	if err != nil {
		writeJobError(w, err)
		return
	}
	defer rows.Close()
	type print struct {
		URL, Status, Date, Timestamp, SHA, Branch, Edition, LicenseLabel string
		Volumes                                                          int
	}
	data := struct {
		Repository, RepositoryURL string
		Prints                    []print
	}{Repository: slug, RepositoryURL: "https://github.com/" + slug}
	for rows.Next() {
		var job print
		var id, settings, assessment string
		var reviewed bool
		var created int64
		if err := rows.Scan(&id, &job.Status, &created, &job.SHA, &job.Branch, &settings, &assessment, &reviewed, &job.Volumes); err != nil {
			writeJobError(w, err)
			return
		}
		var options editionOptions
		if err := json.Unmarshal([]byte(settings), &options); err != nil {
			writeJobError(w, err)
			return
		}
		job.Edition = options.Mode
		if job.Status == "ready" {
			var license licenseAssessment
			if err := json.Unmarshal([]byte(assessment), &license); err != nil {
				writeJobError(w, err)
				return
			}
			switch {
			case reviewed:
				job.LicenseLabel = "License reviewed"
			case license.autoApproved():
				job.LicenseLabel = "License automatically approved"
			case license.Status == licenseMissing:
				job.LicenseLabel = "No root license detected"
			case license.Status == licenseCandidate || license.Status == licenseReview:
				job.LicenseLabel = "License review needed"
			default:
				job.LicenseLabel = "License check unavailable"
			}
		}
		date := time.Unix(created, 0).UTC()
		job.URL, job.Date, job.Timestamp = "/repositories/"+id, humanTimestamp(date), date.Format(time.RFC3339)
		data.Prints = append(data.Prints, job)
	}
	if err := rows.Err(); err != nil {
		writeJobError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := repositoryHistoryTemplate.Execute(w, data); err != nil {
		log.Printf("render repository print history: %v", err)
	}
}
