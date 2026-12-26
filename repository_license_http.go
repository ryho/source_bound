package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"

	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/licensecheck"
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

func featuredLabel(selection, snapshot storedRecord) string {
	if !slices.Contains(selection.FeaturedIDs, snapshot.ID) {
		return ""
	}
	if !featuredFromSnapshot(snapshot).Available {
		return "Featured · hidden"
	}
	return "Featured"
}

func (jobs *repositoryJobs) licensesHTTP(w http.ResponseWriter, r *http.Request) {
	rows, err := jobs.store.list(r.Context(), "snapshot")
	if err != nil {
		writeJobError(w, err)
		return
	}
	selection, err := jobs.featuredSettings(r.Context())
	if err != nil {
		writeJobError(w, err)
		return
	}
	type review struct {
		Featured                              string
		ID, Repository, SHA, License, Message string
		Approved, Deleting                    bool
	}
	var snapshots []review
	for i := len(rows) - 1; i >= 0 && len(snapshots) < 100; i-- {
		record := rows[i]
		if record.Status == "ready" || record.Status == snapshotDeleting {
			job := jobFromRecord(record)
			snapshots = append(snapshots, review{featuredLabel(selection, record), record.ID, record.Repository, record.SHA, record.License.ID, job.licenseMessage(true), job.canDistribute(true), record.Status == snapshotDeleting})
		}
	}
	renderLicensePage(w, "license-list", snapshots)
}

type licenseReviewFile struct {
	Path, URL, Match string
	Unmatched        []string
}

func (jobs *repositoryJobs) licenseReviewFiles(ctx context.Context, job repositoryJob) []licenseReviewFile {
	matches := job.license.RootFiles
	github := githubSHA.MatchString(job.commitSHA) && !isZipSource(job.repository)
	lookup, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	files := make([]licenseReviewFile, 0, len(matches))
	for _, match := range matches {
		file := licenseReviewFile{Path: match.Path, Match: "Unavailable"}
		if github {
			blob := url.URL{Scheme: "https", Host: "github.com", Path: "/" + job.repository + "/blob/" + job.commitSHA + "/" + match.Path}
			file.URL = blob.String()
		}
		if github && jobs.github != nil && match.Percent != nil && *match.Percent < 100 && len(match.Unmatched) == 0 {
			endpoint := job.repository + "/contents/" + url.PathEscape(match.Path) + "?ref=" + job.commitSHA
			var content struct {
				Content, Encoding string
				Size              int
			}
			if err := readGitHubJSON(lookup, jobs.github, endpoint, &content); err == nil && content.Encoding == "base64" && content.Size <= 128<<10 {
				if data, err := base64.StdEncoding.DecodeString(content.Content); err == nil && len(data) == content.Size {
					coverage := licensecheck.Scan(data)
					if match.Percent == nil {
						match.Percent = &coverage.Percent
					}
					match.Unmatched = unmatchedLicenseText(data, coverage)
				}
			}
		}
		if match.Percent != nil {
			file.Match = fmt.Sprintf("%.2f%%", *match.Percent)
		}
		file.Unmatched = match.Unmatched
		files = append(files, file)
	}
	return files
}

func (jobs *repositoryJobs) licenseReviewHTTP(w http.ResponseWriter, r *http.Request) {
	record, err := jobs.store.get(r.Context(), "snapshot", r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return
	}
	job := jobFromRecord(record)
	if job.status != "ready" && job.status != snapshotDeleting {
		writeJobError(w, errNotFound)
		return
	}
	selection, err := jobs.featuredSettings(r.Context())
	if err != nil {
		writeJobError(w, err)
		return
	}
	reviewURL := "/admin/licenses/" + job.id
	files := make([]string, job.printFileCount)
	for i := range files {
		files[i] = fmt.Sprintf("%s/print-files/%d/interior.pdf", reviewURL, i+1)
	}
	source := ""
	archive := isZipSource(job.repository)
	if archive {
		source = job.repository
	} else if job.commitSHA != "" {
		source = "https://github.com/" + job.repository + "/tree/" + job.commitSHA
	}
	renderLicensePage(w, "license-review", struct {
		Featured                                                            string
		Repository, Snapshot, SourceURL, ReviewURL, License, Message, SHA   string
		Evidence, Files                                                     []string
		LicenseFiles                                                        []licenseReviewFile
		CanApprove, CanRebuild, Archive, AtCost, ReviewAtCostOnly, Deleting bool
		ReviewBasis, ApprovalToken, PricingToken, DeleteToken, RebuildToken string
	}{featuredLabel(selection, record), job.repository, snapshotPageURL(job.id), source, reviewURL, job.license.ID, job.licenseMessage(true), job.commitSHA,
		job.license.Evidence, files, jobs.licenseReviewFiles(r.Context(), job), !job.canDistribute(true) && job.printFileCount > 0, job.status == "ready", archive, job.atCost, job.reviewAtCostOnly, job.status == snapshotDeleting, job.reviewBasis, jobs.adminReviewToken(reviewURL), jobs.adminReviewToken(reviewURL + "/pricing"), jobs.adminReviewToken(reviewURL + "/delete"), jobs.adminReviewToken(reviewURL + "/rebuild")})
}

func (jobs *repositoryJobs) rebuildSnapshotHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	reviewURL := "/admin/licenses/" + id
	if !jobs.parseAdminReviewForm(w, r, reviewURL+"/rebuild") {
		return
	}
	if r.PostForm.Get("confirm_rebuild") != "yes" {
		http.Error(w, "Confirm that the site is not in use before rebuilding PDFs.", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if _, ok, err := jobs.store.snapshotOrders(ctx, id); err != nil {
		writeJobError(w, err)
		return
	} else if ok {
		http.Error(w, "This snapshot has a checkout or order and cannot be rebuilt in place.", http.StatusConflict)
		return
	}
	err := jobs.store.update(ctx, "snapshot", id, func(snapshot *storedRecord) error {
		if snapshot.Status != "ready" || snapshot.RebuildBackup != "" {
			return errConflict
		}
		backup, err := json.Marshal(snapshot.Message)
		if err != nil {
			return err
		}
		snapshot.RebuildBackup = string(backup)
		snapshot.Status = "queued"
		snapshot.Message = "PDFs are rebuilding. Downloads and featured display may be temporarily unavailable."
		snapshot.Lease = 0
		return nil
	})
	if err != nil {
		writeJobError(w, err)
		return
	}
	http.Redirect(w, r, snapshotPageURL(id), http.StatusSeeOther)
}

// The token binds an authenticated review form to its action. It works
// through CloudFront even when the original Host or Origin is unavailable.
func (jobs *repositoryJobs) adminReviewToken(action string) string {
	mac := hmac.New(sha256.New, []byte(jobs.adminPassword))
	mac.Write([]byte("sourcebound admin review:" + action))
	return hex.EncodeToString(mac.Sum(nil))
}

func (jobs *repositoryJobs) parseAdminReviewForm(w http.ResponseWriter, r *http.Request, action string) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxMetadataBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid review form.", http.StatusBadRequest)
		return false
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" ||
		!hmac.Equal([]byte(r.PostForm.Get("review_token")), []byte(jobs.adminReviewToken(action))) {
		http.Error(w, "Reload the license review page and submit the form again.", http.StatusForbidden)
		return false
	}
	return true
}

func (jobs *repositoryJobs) savePrintPricingHTTP(w http.ResponseWriter, r *http.Request) {
	if !jobs.parseAdminReviewForm(w, r, "/admin/licenses/"+r.PathValue("id")+"/pricing") {
		return
	}
	pricing := r.PostForm.Get("pricing")
	if pricing != "standard" && pricing != "at-cost" {
		http.Error(w, "Choose a pricing option.", http.StatusBadRequest)
		return
	}
	id := r.PathValue("id")
	err := jobs.store.update(r.Context(), "snapshot", id, func(record *storedRecord) error {
		if record.Status != "ready" || (record.ReviewAtCostOnly && pricing != "at-cost") {
			return errConflict
		}
		record.AtCost = pricing == "at-cost"
		return nil
	})
	if errors.Is(err, errConflict) {
		http.Error(w, "Pricing cannot be changed for this snapshot. Approvals without a book margin lock that pricing.", http.StatusConflict)
		return
	}
	if err != nil {
		writeJobError(w, err)
		return
	}
	http.Redirect(w, r, "/admin/licenses/"+id, http.StatusSeeOther)
}

func (jobs *repositoryJobs) approveLicenseHTTP(w http.ResponseWriter, r *http.Request) {
	if !jobs.parseAdminReviewForm(w, r, "/admin/licenses/"+r.PathValue("id")) {
		return
	}
	if r.PostForm.Get("confirmed") != "yes" {
		http.Error(w, "Confirm that the files and printed notices were reviewed.", http.StatusBadRequest)
		return
	}
	basis := strings.TrimSpace(r.PostForm.Get("basis"))
	scope := r.PostForm.Get("scope")
	if basis == "" || len(basis) > 1000 || (scope != "standard" && scope != "at-cost") {
		http.Error(w, "Record the permission you verified and choose an approval scope.", http.StatusBadRequest)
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
	if job.status != "ready" || job.printFileCount == 0 || job.canDistribute(true) {
		http.Error(w, "Manual approval is available for ready print files awaiting review.", http.StatusConflict)
		return
	}
	err = jobs.store.update(ctx, "snapshot", job.id, func(record *storedRecord) error {
		if !reflect.DeepEqual(record.License, job.license) || record.Status != "ready" || record.SHA != job.commitSHA || record.Prefix != job.artifactPrefix || jobFromRecord(*record).canDistribute(true) {
			return errConflict
		}
		record.Reviewed = true
		record.ReviewBasis = basis
		record.ReviewedAt = time.Now().Unix()
		record.ReviewAtCostOnly = scope == "at-cost"
		if record.ReviewAtCostOnly {
			record.AtCost = true
		}
		return nil
	})
	if errors.Is(err, errConflict) {
		http.Error(w, "The snapshot changed during review. Reload the review page and try again.", http.StatusConflict)
		return
	}
	if err != nil {
		writeJobError(w, err)
		return
	}
	http.Redirect(w, r, "/admin/licenses/"+job.id, http.StatusSeeOther)
}
