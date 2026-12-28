package app

import (
	"context"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	apiv1 "sourcebound/api/v1"
	coverpkg "sourcebound/internal/cover"
	editionpkg "sourcebound/internal/edition"
	snapshotpkg "sourcebound/internal/snapshot"
	sourcepkg "sourcebound/internal/source"
	storepkg "sourcebound/internal/store"
)

func (jobs *application) routes(mux *http.ServeMux) {
	mux.HandleFunc(apiRoute("Contact"), jobs.contactHTTP)
	mux.HandleFunc(apiRoute("LookupRepository"), jobs.lookupHTTP)
	mux.HandleFunc(apiRoute("GetRepositoryAbout"), jobs.repositoryAboutHTTP)
	mux.HandleFunc(apiRoute("ListPrints"), jobs.repositoryHistoryDataHTTP)
	mux.HandleFunc(apiRoute("ListFeatured"), jobs.featuredPrintsHTTP)
	mux.HandleFunc(apiRoute("CreateSnapshot"), jobs.submitHTTP)
	mux.HandleFunc(apiRoute("GetSnapshot"), jobs.infoHTTP)
	mux.HandleFunc(apiRoute("GetSnapshotView"), jobs.snapshotViewHTTP)
	mux.HandleFunc(apiRoute("RequestApprovalEmail"), jobs.requestApprovalEmailHTTP)
	mux.HandleFunc(apiRoute("GetOrder"), jobs.orderViewHTTP)
	mux.HandleFunc(apiRoute("DownloadPrintFile"), jobs.downloadPrintFileHTTP)
	if jobs.adminPassword != "" {
		mux.HandleFunc(apiRoute("AdminHome"), jobs.orderAdmin(func(w http.ResponseWriter, r *http.Request) {
			writeOrdersPage(w, "admin-home", struct{ ServiceSHA string }{currentServiceSHA()})
		}))
		mux.HandleFunc(apiRoute("AdminFeatured"), jobs.orderAdmin(jobs.featuredAdminHTTP))
		mux.HandleFunc(apiRoute("UpdateFeatured"), jobs.orderAdmin(jobs.updateFeaturedHTTP))
		mux.HandleFunc(apiRoute("ListLicenses"), jobs.orderAdmin(jobs.licensesHTTP))
		mux.HandleFunc(apiRoute("ReviewLicense"), jobs.orderAdmin(jobs.licenseReviewHTTP))
		mux.HandleFunc(apiRoute("ApproveLicense"), jobs.orderAdmin(jobs.approveLicenseHTTP))
		mux.HandleFunc(apiRoute("DeleteSnapshot"), jobs.orderAdmin(jobs.deleteSnapshotHTTP))
		mux.HandleFunc(apiRoute("SetPricing"), jobs.orderAdmin(jobs.savePrintPricingHTTP))
		mux.HandleFunc(apiRoute("RebuildSnapshot"), jobs.orderAdmin(jobs.rebuildSnapshotHTTP))
		mux.HandleFunc(apiRoute("AdminDownloadPrintFile"), jobs.orderAdmin(jobs.servePrintFile))
		mux.HandleFunc(apiRoute("SubscribeLulu"), jobs.orderAdmin(jobs.subscribeLuluHTTP))
		mux.HandleFunc(apiRoute("ListOrders"), jobs.orderAdmin(jobs.orderAdminHTTP))
		mux.HandleFunc(apiRoute("ReconcileOrder"), jobs.orderAdmin(jobs.reconcileOrderHTTP))
	}
	if jobs.checkout != nil {
		mux.HandleFunc(apiRoute("GetPrintOptions"), jobs.printOptionsHTTP)
		mux.HandleFunc(apiRoute("QuoteCheckout"), jobs.quoteCheckoutHTTP)
		mux.HandleFunc(apiRoute("EstimateBooks"), jobs.bookEstimateHTTP)
		mux.HandleFunc(apiRoute("StartCheckout"), jobs.startCheckoutHTTP)
		mux.HandleFunc(apiRoute("StripeWebhook"), jobs.stripeWebhookHTTP)
		if jobs.checkout.Lulu != nil {
			mux.HandleFunc(apiRoute("LuluWebhook"), jobs.luluWebhookHTTP)
		}
	}
}

func (jobs *application) lookupHTTP(w http.ResponseWriter, r *http.Request) {
	slug, err := sourcepkg.RepositorySource(r.URL.Query().Get("url"))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if sourcepkg.IsZipSource(slug) && !jobs.isAdmin(r) {
		w.Header().Set("Cache-Control", "no-store")
		writeAPIError(w, http.StatusForbidden, "ZIP imports require administrator access. Sign in at /admin/ first.")
		return
	}
	if archive, ok := sourcepkg.ZipSource(slug); ok {
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		files, _, _, err := sourcepkg.FetchZipSource(ctx, archive)
		if err != nil {
			writeAPIError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeProtoJSON(w, http.StatusOK, &apiv1.RepositoryLookup{RepositoryUrl: archive, BookTitle: sourcepkg.ZipBookTitle(archive, files)})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	edition, err := sourcepkg.ResolveRepositoryEdition(ctx, jobs.github, slug)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}
	message := &apiv1.RepositoryLookup{OrnamentPath: coverpkg.MakeOrnament(slug, edition.Sha, 1).SvgPath(), RepositoryUrl: "https://github.com/" + slug,
		Branch: edition.Branch, CurrentSha: edition.Sha, CommitDate: edition.Committed.Format(time.RFC3339)}
	rows, err := jobs.store.ListRepository(ctx, slug)
	if err != nil {
		writeJobError(w, err)
		return
	}
	var best *storepkg.StoredRecord
	for i := range rows {
		r := &rows[i]
		if !strings.EqualFold(r.Repository, slug) || r.Status != "ready" {
			continue
		}
		if best == nil || (r.SHA == edition.Sha && best.SHA != edition.Sha) || (r.SHA == best.SHA && r.Created > best.Created) || (best.SHA != edition.Sha && r.Created > best.Created) {
			best = r
		}
	}
	if best != nil {
		message.Snapshot = jobs.distributionMessage(snapshotpkg.JobFromRecord(*best))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeProtoJSON(w, http.StatusOK, message)
}

func (jobs *application) distributionMessage(job snapshotpkg.Job) *apiv1.RepositoryJob {
	message := job.APIMessage()
	if job.Status != "ready" {
		return message
	}
	message.LicenseStatus = job.LicenseStatus()
	message.LicenseId = job.License.ID
	message.LicenseMessage = job.LicenseMessage(jobs.enforceLicense)
	if jobs.checkout != nil && job.CanDistribute(jobs.enforceLicense) && (jobs.checkout.Lulu == nil || jobs.checkout.Lulu.Supports(job)) {
		message.LicenseMessage += " Checkout is available."
	}
	if !job.CanDistribute(jobs.enforceLicense) {
		message.PdfUrl = ""
		for _, volume := range message.Volumes {
			volume.PdfUrl = ""
		}
	}
	return message
}

func (jobs *application) submitHTTP(w http.ResponseWriter, r *http.Request) {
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
	slug, err := sourcepkg.RepositorySource(submission.GetRepositoryUrl())
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if sourcepkg.IsZipSource(slug) && !jobs.isAdmin(r) {
		w.Header().Set("Cache-Control", "no-store")
		writeAPIError(w, http.StatusForbidden, "ZIP imports require administrator access. Sign in at /admin/ first.")
		return
	}
	options := editionpkg.EditionOptions{BookTitle: strings.TrimSpace(submission.GetBookTitle()), CoverColor: submission.GetCoverColor(), Mode: submission.GetEdition(), Include: submission.GetIncludePaths(), Exclude: submission.GetExcludePaths()}
	if err := options.Validate(slug); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	retryAfter, err := jobs.store.ReserveRender(r.Context(), storepkg.RateLimitSource(r.RemoteAddr), time.Now())
	if err != nil {
		writeJobError(w, err)
		return
	}
	if retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(int64((retryAfter+time.Second-1)/time.Second), 10))
		writeAPIError(w, http.StatusTooManyRequests, "PDF generation limit reached. Please try again later.")
		return
	}
	edition := sourcepkg.RepositoryEdition{Repository: slug}
	if expected := submission.GetExpectedSha(); expected != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		edition, err = sourcepkg.ResolveRepositoryEdition(ctx, jobs.github, slug)
		if err != nil {
			writeAPIError(w, http.StatusBadGateway, err.Error())
			return
		}
		if edition.Sha != expected {
			writeAPIError(w, http.StatusConflict, "The GitHub SHA changed. Look up the repository again before taking a snapshot.")
			return
		}
	}
	job, err := jobs.snapshots().Create(r.Context(), edition, options)
	if err != nil {
		writeJobError(w, err)
		return
	}
	message := job.APIMessage()
	w.Header().Set("Location", message.GetPermalink())
	writeProtoJSON(w, http.StatusAccepted, message)
}

func (jobs *application) infoHTTP(w http.ResponseWriter, r *http.Request) {
	job, err := jobs.snapshots().Find(r.Context(), r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeProtoJSON(w, http.StatusOK, jobs.distributionMessage(job))
}

func writeJobError(w http.ResponseWriter, err error) {
	if errors.Is(err, storepkg.ErrNotFound) {
		writeAPIError(w, http.StatusNotFound, "repository job or finished PDF not found")
		return
	}
	log.Printf("repository database: %v", err)
	writeAPIError(w, http.StatusInternalServerError, "could not access the repository job database")
}
