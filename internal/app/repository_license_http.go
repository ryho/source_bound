package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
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

	apiv1 "sourcebound/api/v1"
	licensepkg "sourcebound/internal/license"
	snapshotpkg "sourcebound/internal/snapshot"
	sourcepkg "sourcebound/internal/source"
	storepkg "sourcebound/internal/store"
	"sourcebound/web"
)

var licensesTemplate = template.Must(template.New("licenses").Parse(web.OrdersHTML + web.LicensesHTML))

func (jobs *application) allowDistributionHTTP(w http.ResponseWriter, r *http.Request) bool {
	if !jobs.enforceLicense {
		return true
	}
	job, err := jobs.snapshots().Find(r.Context(), r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return false
	}
	if !job.CanDistribute(true) {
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

func featuredLabel(selection, snapshot storepkg.StoredRecord) string {
	if !slices.Contains(selection.FeaturedIDs, snapshot.ID) {
		return ""
	}
	if !featuredFromSnapshot(snapshot).Available {
		return "Featured · hidden"
	}
	return "Featured"
}

func (jobs *application) licensesHTTP(w http.ResponseWriter, r *http.Request) {
	rows, err := jobs.store.List(r.Context(), "snapshot")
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
			job := snapshotpkg.JobFromRecord(record)
			snapshots = append(snapshots, review{featuredLabel(selection, record), record.ID, record.Repository, record.SHA, record.License.ID, job.LicenseMessage(true), job.CanDistribute(true), record.Status == snapshotDeleting})
		}
	}
	renderLicensePage(w, "license-list", snapshots)
}

type licenseReviewFile struct {
	Path, URL, Match string
	Unmatched        []string
}

func (jobs *application) licenseReviewFiles(ctx context.Context, job snapshotpkg.Job) []licenseReviewFile {
	matches := job.License.RootFiles
	github := sourcepkg.GithubSHA.MatchString(job.CommitSHA) && !sourcepkg.IsZipSource(job.Repository)
	lookup, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	files := make([]licenseReviewFile, 0, len(matches))
	for _, match := range matches {
		file := licenseReviewFile{Path: match.Path, Match: "Unavailable"}
		if github {
			blob := url.URL{Scheme: "https", Host: "github.com", Path: "/" + job.Repository + "/blob/" + job.CommitSHA + "/" + match.Path}
			file.URL = blob.String()
		}
		if github && jobs.github != nil && match.Percent != nil && *match.Percent < 100 && len(match.Unmatched) == 0 {
			endpoint := job.Repository + "/contents/" + url.PathEscape(match.Path) + "?ref=" + job.CommitSHA
			var content struct {
				Content, Encoding string
				Size              int
			}
			if err := sourcepkg.ReadGitHubJSON(lookup, jobs.github, endpoint, &content); err == nil && content.Encoding == "base64" && content.Size <= 128<<10 {
				if data, err := base64.StdEncoding.DecodeString(content.Content); err == nil && len(data) == content.Size {
					coverage := licensecheck.Scan(data)
					if match.Percent == nil {
						match.Percent = &coverage.Percent
					}
					match.Unmatched = licensepkg.UnmatchedLicenseText(data, coverage)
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

func (jobs *application) licenseReviewHTTP(w http.ResponseWriter, r *http.Request) {
	record, err := jobs.store.Get(r.Context(), "snapshot", r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return
	}
	job := snapshotpkg.JobFromRecord(record)
	if job.Status != "ready" && job.Status != snapshotDeleting {
		writeJobError(w, storepkg.ErrNotFound)
		return
	}
	selection, err := jobs.featuredSettings(r.Context())
	if err != nil {
		writeJobError(w, err)
		return
	}
	reviewURL := "/admin/licenses/" + job.Id
	files := make([]string, job.PrintFileCount)
	for i := range files {
		files[i] = fmt.Sprintf("%s/print-files/%d/interior.pdf", reviewURL, i+1)
	}
	source := ""
	archive := sourcepkg.IsZipSource(job.Repository)
	if archive {
		source = job.Repository
	} else if job.CommitSHA != "" {
		source = "https://github.com/" + job.Repository + "/tree/" + job.CommitSHA
	}
	bookTitle := record.Options.BookTitle
	if archive && bookTitle == "" {
		bookTitle = sourcepkg.ZipBookTitle(source, nil)
	}
	renderLicensePage(w, "license-review", struct {
		Featured                                                            string
		BookTitle                                                           string
		Repository, Snapshot, SourceURL, ReviewURL, License, Message, SHA   string
		Evidence, Files                                                     []string
		LicenseFiles                                                        []licenseReviewFile
		CanApprove, CanRebuild, Archive, AtCost, ReviewAtCostOnly, Deleting bool
		ReviewBasis, ApprovalToken, PricingToken, DeleteToken, RebuildToken string
	}{bookTitle, featuredLabel(selection, record), job.Repository, snapshotpkg.SnapshotPageURL(job.Id), source, reviewURL, job.License.ID, job.LicenseMessage(true), job.CommitSHA,
		job.License.Evidence, files, jobs.licenseReviewFiles(r.Context(), job), !job.CanDistribute(true) && job.PrintFileCount > 0, job.Status == "ready", archive, job.AtCost, job.ReviewAtCostOnly, job.Status == snapshotDeleting, job.ReviewBasis, jobs.adminReviewToken(reviewURL), jobs.adminReviewToken(reviewURL + "/pricing"), jobs.adminReviewToken(reviewURL + "/delete"), jobs.adminReviewToken(reviewURL + "/rebuild")})
}

func (jobs *application) rebuildSnapshotHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	reviewURL := "/admin/licenses/" + id
	form := &apiv1.RebuildRequest{}
	if !jobs.parseAdminReviewForm(w, r, reviewURL+"/rebuild", form) {
		return
	}
	if form.ConfirmRebuild != "yes" {
		http.Error(w, "Confirm that the site is not in use before rebuilding PDFs.", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if _, ok, err := jobs.store.SnapshotOrders(ctx, id); err != nil {
		writeJobError(w, err)
		return
	} else if ok {
		http.Error(w, "This run has an order or a checkout that has not been expired for at least one hour.", http.StatusConflict)
		return
	}
	err := jobs.store.Update(ctx, "snapshot", id, func(snapshot *storepkg.StoredRecord) error {
		if snapshot.Status != "ready" || snapshot.RebuildBackup != "" {
			return storepkg.ErrConflict
		}
		backup, err := json.Marshal(snapshot.Message)
		if err != nil {
			return err
		}
		if form.BookTitle != "" {
			title := strings.TrimSpace(form.BookTitle)
			if !sourcepkg.IsZipSource(snapshot.Repository) || !sourcepkg.ValidBookTitle(title) {
				return storepkg.ErrConflict
			}
			snapshot.Options.PendingTitle = title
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
	http.Redirect(w, r, snapshotpkg.SnapshotPageURL(id), http.StatusSeeOther)
}

// The token binds an authenticated review form to its action. It works
// through CloudFront even when the original Host or Origin is unavailable.
func (jobs *application) adminReviewToken(action string) string {
	mac := hmac.New(sha256.New, []byte(jobs.adminPassword))
	mac.Write([]byte("sourcebound admin review:" + action))
	return hex.EncodeToString(mac.Sum(nil))
}

func (jobs *application) parseAdminReviewForm(w http.ResponseWriter, r *http.Request, action string, form reviewForm) bool {
	limit := int64(maxMetadataBytes)
	if action == featuredAdminPath {
		limit = 1 << 20
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := bindForm(r, form); err != nil {
		http.Error(w, "Invalid review form.", http.StatusBadRequest)
		return false
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" ||
		!hmac.Equal([]byte(form.GetReviewToken()), []byte(jobs.adminReviewToken(action))) {
		http.Error(w, "Reload the license review page and submit the form again.", http.StatusForbidden)
		return false
	}
	return true
}

func (jobs *application) savePrintPricingHTTP(w http.ResponseWriter, r *http.Request) {
	form := &apiv1.PricingRequest{}
	if !jobs.parseAdminReviewForm(w, r, "/admin/licenses/"+r.PathValue("id")+"/pricing", form) {
		return
	}
	pricing := form.Pricing
	if pricing != "standard" && pricing != "at-cost" {
		http.Error(w, "Choose a pricing option.", http.StatusBadRequest)
		return
	}
	id := r.PathValue("id")
	err := jobs.store.Update(r.Context(), "snapshot", id, func(record *storepkg.StoredRecord) error {
		if record.Status != "ready" || (record.ReviewAtCostOnly && pricing != "at-cost") {
			return storepkg.ErrConflict
		}
		record.AtCost = pricing == "at-cost"
		return nil
	})
	if errors.Is(err, storepkg.ErrConflict) {
		http.Error(w, "Pricing cannot be changed for this snapshot. Approvals without a book margin lock that pricing.", http.StatusConflict)
		return
	}
	if err != nil {
		writeJobError(w, err)
		return
	}
	http.Redirect(w, r, "/admin/licenses/"+id, http.StatusSeeOther)
}

func (jobs *application) approveLicenseHTTP(w http.ResponseWriter, r *http.Request) {
	form := &apiv1.ApprovalRequest{}
	if !jobs.parseAdminReviewForm(w, r, "/admin/licenses/"+r.PathValue("id"), form) {
		return
	}
	if form.Confirmed != "yes" {
		http.Error(w, "Confirm that the files and printed notices were reviewed.", http.StatusBadRequest)
		return
	}
	basis := strings.TrimSpace(form.Basis)
	scope := form.Scope
	if basis == "" || len(basis) > 1000 || (scope != "standard" && scope != "at-cost") {
		http.Error(w, "Record the permission you verified and choose an approval scope.", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	job, err := jobs.snapshots().Find(ctx, r.PathValue("id"))
	if errors.Is(err, storepkg.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		writeJobError(w, err)
		return
	}
	if job.Status != "ready" || job.PrintFileCount == 0 || job.CanDistribute(true) {
		http.Error(w, "Manual approval is available for ready print files awaiting review.", http.StatusConflict)
		return
	}
	err = jobs.store.Update(ctx, "snapshot", job.Id, func(record *storepkg.StoredRecord) error {
		if !reflect.DeepEqual(record.License, job.License) || record.Status != "ready" || record.SHA != job.CommitSHA || record.Prefix != job.ArtifactPrefix || snapshotpkg.JobFromRecord(*record).CanDistribute(true) {
			return storepkg.ErrConflict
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
	if errors.Is(err, storepkg.ErrConflict) {
		http.Error(w, "The snapshot changed during review. Reload the review page and try again.", http.StatusConflict)
		return
	}
	if err != nil {
		writeJobError(w, err)
		return
	}
	http.Redirect(w, r, "/admin/licenses/"+job.Id, http.StatusSeeOther)
}
