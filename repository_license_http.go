package main

import (
	_ "embed"

	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"reflect"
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
	rows, err := jobs.store.list(r.Context(), "snapshot")
	if err != nil {
		writeJobError(w, err)
		return
	}
	type review struct{ ID, Repository, SHA, License, Message string }
	var snapshots []review
	for i := len(rows) - 1; i >= 0 && len(snapshots) < 100; i-- {
		record := rows[i]
		if record.Status == "ready" {
			job := jobFromRecord(record)
			snapshots = append(snapshots, review{record.ID, record.Repository, record.SHA, record.License.ID, job.licenseMessage(true)})
		}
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
		writeJobError(w, errNotFound)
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
	if errors.Is(err, errNotFound) {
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
	err = jobs.store.update(ctx, "snapshot", job.id, func(record *storedRecord) error {
		if !reflect.DeepEqual(record.License, job.license) || record.Status != "ready" || record.License.Status != licenseCandidate || !record.License.NoticesIncluded || !allowedPrintLicenses[record.License.ID] {
			return errConflict
		}
		record.Reviewed = true
		return nil
	})
	if err != nil {
		writeJobError(w, err)
		return
	}
	http.Redirect(w, r, "/admin/licenses/"+job.id, http.StatusSeeOther)
}
