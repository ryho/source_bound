package main

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
)

//go:embed web/licenses.html
var licensesHTML string

var licensesTemplate = template.Must(template.New("licenses").Parse(ordersHTML + licensesHTML))

func (jobs *repositoryJobs) allowDistributionHTTP(w http.ResponseWriter, r *http.Request) bool {
	if !jobs.enforceLicense {
		return true
	}
	job, err := jobs.find(r.Context(), r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return false
	}
	if !job.canDistribute(true) {
		w.Header().Set("Cache-Control", "no-store")
		writeAPIError(w, http.StatusForbidden, "This snapshot needs a license review before downloads.")
		return false
	}
	return true
}

func renderLicensePage(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	if err := licensesTemplate.ExecuteTemplate(w, name, data); err != nil {
		log.Printf("render license review: %v", err)
	}
}

func (jobs *repositoryJobs) licensesHTTP(w http.ResponseWriter, r *http.Request) {
	rows, err := jobs.db.QueryContext(r.Context(), `
		SELECT id, repository, commit_sha, license_assessment, license_reviewed_at IS NOT NULL
		FROM repository_jobs WHERE status = 'ready'
		ORDER BY (license_reviewed_at IS NOT NULL), created_at DESC, rowid DESC LIMIT 100`)
	if err != nil {
		writeJobError(w, err)
		return
	}
	defer rows.Close()
	type review struct {
		ID, Repository, SHA, License, Message string
	}
	var snapshots []review
	for rows.Next() {
		var item review
		var data string
		var job repositoryJob
		if err := rows.Scan(&item.ID, &item.Repository, &item.SHA, &data, &job.licenseReviewed); err != nil {
			writeJobError(w, err)
			return
		}
		if err := json.Unmarshal([]byte(data), &job.license); err != nil {
			writeJobError(w, err)
			return
		}
		item.License, item.Message = job.license.ID, job.licenseMessage(true)
		snapshots = append(snapshots, item)
	}
	if err := rows.Err(); err != nil {
		writeJobError(w, err)
		return
	}
	renderLicensePage(w, "license-list", snapshots)
}

func (jobs *repositoryJobs) licenseReviewHTTP(w http.ResponseWriter, r *http.Request) {
	job, err := jobs.find(r.Context(), r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return
	}
	if job.status != "ready" {
		writeJobError(w, sql.ErrNoRows)
		return
	}
	reviewURL := "/admin/licenses/" + job.id
	files := make([]string, job.printFileCount)
	for i := range files {
		files[i] = fmt.Sprintf("%s/print-files/%d/interior.pdf", reviewURL, i+1)
	}
	source := ""
	if job.commitSHA != "" {
		source = "https://github.com/" + job.repository + "/tree/" + job.commitSHA
	}
	renderLicensePage(w, "license-review", struct {
		Repository, Snapshot, SourceURL, ReviewURL, License, Message string
		Evidence, Files                                              []string
		CanApprove                                                   bool
	}{job.repository, "/repositories/" + job.id, source, reviewURL, job.license.ID, job.licenseMessage(true),
		job.license.Evidence, files, job.license.Status == licenseCandidate && job.license.NoticesIncluded && !job.license.autoApproved() && !job.licenseReviewed})
}

func (jobs *repositoryJobs) approveLicenseHTTP(w http.ResponseWriter, r *http.Request) {
	origin, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || origin.Host != r.Host || (origin.Scheme != "https" && origin.Scheme != "http") ||
		origin.User != nil || origin.Path != "" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "Approve from the license review page.", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMetadataBytes)
	if err := r.ParseForm(); err != nil || r.PostForm.Get("confirmed") != "yes" {
		http.Error(w, "Confirm that the files and printed notices were reviewed.", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	job, err := jobs.find(ctx, r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		writeJobError(w, err)
		return
	}
	if job.status != "ready" || job.license.Status != licenseCandidate || !job.license.NoticesIncluded || !allowedPrintLicenses[job.license.ID] {
		http.Error(w, "This snapshot needs a new license and notices assessment or is outside the license allowlist.", http.StatusConflict)
		return
	}
	assessment, err := json.Marshal(job.license)
	if err != nil {
		writeJobError(w, err)
		return
	}
	result, err := jobs.db.ExecContext(ctx, `
		UPDATE repository_jobs SET license_reviewed_at = COALESCE(license_reviewed_at, unixepoch())
		WHERE id = ? AND status = 'ready' AND license_assessment = ?`, job.id, string(assessment))
	if err != nil {
		writeJobError(w, err)
		return
	}
	updated, err := result.RowsAffected()
	if err != nil {
		writeJobError(w, err)
		return
	}
	if updated == 0 {
		http.Error(w, "The license assessment changed. Review the snapshot again.", http.StatusConflict)
		return
	}
	http.Redirect(w, r, "/admin/licenses/"+job.id, http.StatusSeeOther)
}
