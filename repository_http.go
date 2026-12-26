package main

import (
	"context"

	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	apiv1 "sourcebound/api/v1"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func snapshotPageURL(id string) string {
	return "/snapshot.html?id=" + url.QueryEscape(id)
}

func (jobs *repositoryJobs) routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/contact", jobs.contactHTTP)
	mux.HandleFunc("GET /v1/repositories/lookup", jobs.lookupHTTP)
	mux.HandleFunc("GET /v1/repositories/about", jobs.repositoryAboutHTTP)
	mux.HandleFunc("GET /v1/prints", jobs.repositoryHistoryDataHTTP)
	mux.HandleFunc("GET /v1/featured", jobs.featuredPrintsHTTP)
	mux.HandleFunc("POST /v1/repositories", jobs.submitHTTP)
	mux.HandleFunc("GET /v1/repositories/{id}", jobs.infoHTTP)
	mux.HandleFunc("GET /v1/repositories/{id}/view", jobs.snapshotViewHTTP)
	mux.HandleFunc("GET /v1/orders/{id}", jobs.orderViewHTTP)
	mux.HandleFunc("GET /repositories/{id}/print-files/{number}/{file}", jobs.downloadPrintFileHTTP)
	if jobs.adminPassword != "" {
		mux.HandleFunc("GET /admin/{$}", jobs.orderAdmin(func(w http.ResponseWriter, r *http.Request) {
			writeOrdersPage(w, "admin-home", struct{ ServiceSHA string }{currentServiceSHA()})
		}))
		mux.HandleFunc("GET "+featuredAdminPath, jobs.orderAdmin(jobs.featuredAdminHTTP))
		mux.HandleFunc("POST "+featuredAdminPath, jobs.orderAdmin(jobs.updateFeaturedHTTP))
		mux.HandleFunc("GET /admin/licenses", jobs.orderAdmin(jobs.licensesHTTP))
		mux.HandleFunc("GET /admin/licenses/{id}", jobs.orderAdmin(jobs.licenseReviewHTTP))
		mux.HandleFunc("POST /admin/licenses/{id}", jobs.orderAdmin(jobs.approveLicenseHTTP))
		mux.HandleFunc("POST /admin/licenses/{id}/delete", jobs.orderAdmin(jobs.deleteSnapshotHTTP))
		mux.HandleFunc("POST /admin/licenses/{id}/pricing", jobs.orderAdmin(jobs.savePrintPricingHTTP))
		mux.HandleFunc("POST /admin/licenses/{id}/rebuild", jobs.orderAdmin(jobs.rebuildSnapshotHTTP))
		mux.HandleFunc("GET /admin/licenses/{id}/print-files/{number}/{file}", jobs.orderAdmin(jobs.servePrintFile))
		mux.HandleFunc("POST "+luluSubscriptionPath, jobs.orderAdmin(jobs.subscribeLuluHTTP))
		mux.HandleFunc("GET /admin/orders", jobs.orderAdmin(jobs.orderAdminHTTP))
		mux.HandleFunc("POST /admin/orders/{id}/reconcile", jobs.orderAdmin(jobs.reconcileOrderHTTP))
	}
	if jobs.checkout != nil {
		mux.HandleFunc("GET /v1/print-options", jobs.printOptionsHTTP)
		mux.HandleFunc("POST /v1/repositories/{id}/quote", jobs.quoteCheckoutHTTP)
		mux.HandleFunc("POST /v1/repositories/{id}/book-estimate", jobs.bookEstimateHTTP)
		mux.HandleFunc("POST /repositories/{id}/checkout", jobs.startCheckoutHTTP)
		mux.HandleFunc("POST /v1/stripe/webhook", jobs.stripeWebhookHTTP)
		if jobs.checkout.lulu != nil {
			mux.HandleFunc("POST "+luluWebhookPath, jobs.luluWebhookHTTP)
		}
	}
}

func (jobs *repositoryJobs) lookupHTTP(w http.ResponseWriter, r *http.Request) {
	slug, err := repositorySource(r.URL.Query().Get("url"))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if archive, ok := zipSource(slug); ok {
		w.Header().Set("Cache-Control", "no-store")
		writeProtoJSON(w, http.StatusOK, &apiv1.RepositoryLookup{RepositoryUrl: archive})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	edition, err := resolveRepositoryEdition(ctx, jobs.github, slug)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}
	message := &apiv1.RepositoryLookup{OrnamentPath: makeOrnament(slug, edition.sha, 1).svgPath(), RepositoryUrl: "https://github.com/" + slug,
		Branch: edition.branch, CurrentSha: edition.sha, CommitDate: edition.committed.Format(time.RFC3339)}
	rows, err := jobs.store.listRepository(ctx, slug)
	if err != nil {
		writeJobError(w, err)
		return
	}
	var best *storedRecord
	for i := range rows {
		r := &rows[i]
		if !strings.EqualFold(r.Repository, slug) || r.Status != "ready" {
			continue
		}
		if best == nil || (r.SHA == edition.sha && best.SHA != edition.sha) || (r.SHA == best.SHA && r.Created > best.Created) || (best.SHA != edition.sha && r.Created > best.Created) {
			best = r
		}
	}
	if best != nil {
		message.Snapshot = jobs.distributionMessage(jobFromRecord(*best))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeProtoJSON(w, http.StatusOK, message)
}

func (job repositoryJob) apiMessage() *apiv1.RepositoryJob {
	message := &apiv1.RepositoryJob{
		Id:            job.id,
		RepositoryUrl: repositorySourceURL(job.repository),
		Status:        job.status,
		Permalink:     snapshotPageURL(job.id),
		Error:         job.message,
		CreatedAt:     time.Unix(job.createdAt, 0).UTC().Format(time.RFC3339),
		SourceFiles:   int32(job.sourceFiles),
		SkippedFiles:  int32(job.skippedFiles),
		Branch:        job.branch,
		CommitSha:     job.commitSHA,
		CommitDate:    job.commitDate,
		Edition:       job.options.Mode,
		CoverColor:    job.options.CoverColor,
		OmittedFiles:  job.omitted,
	}
	if job.finishedAt.Valid {
		message.FinishedAt = time.Unix(job.finishedAt.Int64, 0).UTC().Format(time.RFC3339)
	}
	for i, pages := range job.volumePages {
		message.Volumes = append(message.Volumes, &apiv1.RepositoryVolume{
			Number: int32(i + 1), Pages: int32(pages), PdfUrl: printFilePath(job.id, i+1) + "/interior.pdf",
		})
	}
	return message
}

func (jobs *repositoryJobs) distributionMessage(job repositoryJob) *apiv1.RepositoryJob {
	message := job.apiMessage()
	if job.status != "ready" {
		return message
	}
	message.LicenseStatus = job.licenseStatus()
	message.LicenseId = job.license.ID
	message.LicenseMessage = job.licenseMessage(jobs.enforceLicense)
	if jobs.checkout != nil && job.canDistribute(jobs.enforceLicense) && (jobs.checkout.lulu == nil || jobs.checkout.lulu.supports(job)) {
		message.LicenseMessage += " Checkout is available."
	}
	if !job.canDistribute(jobs.enforceLicense) {
		message.PdfUrl = ""
		for _, volume := range message.Volumes {
			volume.PdfUrl = ""
		}
	}
	return message
}

func (jobs *repositoryJobs) submitHTTP(w http.ResponseWriter, r *http.Request) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var decode func([]byte, proto.Message) error
	switch mediaType {
	case "application/json":
		decode = protojson.Unmarshal
	case "application/proto", "application/protobuf":
		decode = proto.Unmarshal
	default:
		writeAPIError(w, http.StatusUnsupportedMediaType, "expected JSON or Protobuf repository submission")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxMetadataBytes))
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "repository submission exceeds 4 KiB")
		return
	}
	var submission apiv1.SubmitRepository
	if err != nil || decode(data, &submission) != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid repository submission")
		return
	}
	slug, err := repositorySource(submission.GetRepositoryUrl())
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	options := editionOptions{CoverColor: submission.GetCoverColor(), Mode: submission.GetEdition(), Include: submission.GetIncludePaths(), Exclude: submission.GetExcludePaths()}
	if err := options.validate(slug); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	retryAfter, err := jobs.store.reserveRender(r.Context(), rateLimitSource(r.RemoteAddr), time.Now())
	if err != nil {
		writeJobError(w, err)
		return
	}
	if retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(int64((retryAfter+time.Second-1)/time.Second), 10))
		writeAPIError(w, http.StatusTooManyRequests, "PDF generation limit reached. Please try again later.")
		return
	}
	edition := repositoryEdition{repository: slug}
	if expected := submission.GetExpectedSha(); expected != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		edition, err = resolveRepositoryEdition(ctx, jobs.github, slug)
		if err != nil {
			writeAPIError(w, http.StatusBadGateway, err.Error())
			return
		}
		if edition.sha != expected {
			writeAPIError(w, http.StatusConflict, "The GitHub SHA changed. Look up the repository again before taking a snapshot.")
			return
		}
	}
	job, err := jobs.create(r.Context(), edition, options)
	if err != nil {
		writeJobError(w, err)
		return
	}
	message := job.apiMessage()
	w.Header().Set("Location", message.GetPermalink())
	writeProtoJSON(w, http.StatusAccepted, message)
}

func (jobs *repositoryJobs) infoHTTP(w http.ResponseWriter, r *http.Request) {
	job, err := jobs.find(r.Context(), r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeProtoJSON(w, http.StatusOK, jobs.distributionMessage(job))
}

func writeJobError(w http.ResponseWriter, err error) {
	if errors.Is(err, errNotFound) {
		writeAPIError(w, http.StatusNotFound, "repository job or finished PDF not found")
		return
	}
	log.Printf("repository database: %v", err)
	writeAPIError(w, http.StatusInternalServerError, "could not access the repository job database")
}
