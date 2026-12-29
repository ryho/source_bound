package snapshot

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"reflect"
	"slices"
	"time"

	bookpkg "sourcebound/internal/book"
	coverpkg "sourcebound/internal/cover"
	editionpkg "sourcebound/internal/edition"
	licensepkg "sourcebound/internal/license"
	sourcepkg "sourcebound/internal/source"
	storepkg "sourcebound/internal/store"
)

type Job struct {
	RepositoryDescription                     *string
	Id, Repository, Status, message           string
	branch, CommitSHA, commitDate             string
	createdAt                                 int64
	finishedAt                                storepkg.OptionalTimestamp
	sourceFiles, skippedFiles                 int
	options                                   editionpkg.EditionOptions
	omitted                                   []string
	VolumePages                               []int
	PrintPages                                []int
	PrintFileCount                            int
	ArtifactPrefix                            string
	License                                   licensepkg.LicenseAssessment
	licenseReviewed, AtCost, ReviewAtCostOnly bool
	ReviewBasis                               string
}

type Claim struct {
	Id, repository                 string
	Attempt                        int64
	branch, sha, date, optionsJSON string
	Rebuild                        bool
}

const (
	repositoryJobTimeout = 60 * time.Second
	repositoryLease      = 90 * time.Second
)

func JobFromRecord(r storepkg.StoredRecord) Job {
	return Job{RepositoryDescription: r.RepositoryDescription, Id: r.ID, Repository: r.Repository, Status: r.Status, message: r.Message, branch: r.Branch, CommitSHA: r.SHA, commitDate: r.CommitDate, createdAt: r.Created, finishedAt: storepkg.OptionalTimestamp{Int64: r.Finished, Valid: r.Finished > 0}, sourceFiles: r.SourceFiles, skippedFiles: r.SkippedFiles, options: r.Options, omitted: r.Omitted, VolumePages: r.PrintPages, PrintPages: r.PrintPages, PrintFileCount: len(r.PrintPages), ArtifactPrefix: r.Prefix, License: r.License, licenseReviewed: r.Reviewed, AtCost: r.AtCost, ReviewAtCostOnly: r.ReviewAtCostOnly, ReviewBasis: r.ReviewBasis}
}

func (jobs *Service) Create(ctx context.Context, e sourcepkg.RepositoryEdition, o editionpkg.EditionOptions) (Job, error) {
	r := storepkg.StoredRecord{ID: rand.Text(), Kind: "snapshot", RepositoryDescription: e.Description, Repository: e.Repository, Status: "queued", Branch: e.Branch, SHA: e.Sha, Created: time.Now().Unix(), Options: o}
	if !e.Committed.IsZero() {
		r.CommitDate = e.Committed.Format(time.RFC3339)
	}
	err := jobs.Store.Put(ctx, &r)
	return JobFromRecord(r), err
}

func (jobs *Service) Find(ctx context.Context, id string) (Job, error) {
	r, err := jobs.Store.Get(ctx, "snapshot", id)
	return JobFromRecord(r), err
}

func (jobs *Service) claim(ctx context.Context) (Claim, error) {
	rows, err := jobs.Store.ListWork(ctx, "render")
	if err != nil {
		return Claim{}, err
	}
	running, e := jobs.Store.ListWork(ctx, "running")
	if e != nil {
		return Claim{}, e
	}
	for _, r := range running {
		if r.Lease <= time.Now().Unix() {
			rows = append(rows, r)
		}
	}
	for _, candidate := range rows {
		claim, err := jobs.ClaimSnapshot(ctx, candidate.ID)
		if errors.Is(err, storepkg.ErrConflict) {
			continue
		}
		return claim, err
	}
	return Claim{}, storepkg.ErrNotFound
}

func (jobs *Service) Run(ctx context.Context, client *http.Client) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		claim, err := jobs.claim(ctx)
		if err == nil {
			jobs.Process(ctx, client, claim)
			continue
		}
		if !errors.Is(err, storepkg.ErrNotFound) && ctx.Err() == nil {
			log.Printf("claim repository job: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (jobs *Service) Process(ctx context.Context, client *http.Client, claim Claim) {
	work, cancel := context.WithTimeout(ctx, repositoryJobTimeout)
	defer cancel()
	edition := sourcepkg.RepositoryEdition{Repository: claim.repository, Branch: claim.branch, Sha: claim.sha}
	var err error
	archive, isZip := sourcepkg.ZipSource(claim.repository)
	if !isZip && claim.sha == "" {
		edition, err = sourcepkg.ResolveRepositoryEdition(work, client, claim.repository)
	} else if !isZip {
		edition.Committed, err = time.Parse(time.RFC3339, claim.date)
	}
	var files, selected []sourcepkg.SourceFile
	var license licensepkg.LicenseAssessment
	var skipped int
	var volumes []bookpkg.RepositoryVolume
	var options editionpkg.EditionOptions
	var omitted []string
	if err == nil {
		err = json.Unmarshal([]byte(claim.optionsJSON), &options)
	}
	if err == nil {
		if isZip {
			files, skipped, edition.Sha, err = sourcepkg.FetchZipSource(work, archive)
			edition.Committed = time.Now().UTC()
		} else {
			files, skipped, err = sourcepkg.FetchRepository(work, client, edition)
		}
	}
	if err == nil {
		selected, omitted, err = editionpkg.SelectEditionFiles(files, options)
	}
	if err == nil {
		if isZip {
			edition.BookTitle = options.BookTitle
			if options.PendingTitle != "" {
				edition.BookTitle = options.PendingTitle
			}
			if edition.BookTitle == "" {
				edition.BookTitle = sourcepkg.ZipBookTitle(archive, files)
			}
		}
		edition.Mode = options.Mode
		edition.CoverColor = options.CoverColor
		if edition.CoverColor == "" {
			edition.CoverColor = coverpkg.DefaultCoverColor
		}
		license = licensepkg.AssessRepositoryLicense(files, selected)
		edition.RepeatReadme = license.Status == licensepkg.LicenseMissing
		notices := bookpkg.RepositoryNotices(files, selected)
		volumes, err = bookpkg.RenderRepositoryVolumes(work, selected, &edition, notices)
		license.NoticesIncluded = notices.HasContent() && err == nil
	}
	prefix := ""
	if err == nil && jobs.Artifacts != nil {
		prefix = fmt.Sprintf("snapshots/%s/attempt-%d", claim.Id, claim.Attempt)
		err = jobs.UploadArtifacts(work, prefix, volumes)
	}
	save, cancelSave := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelSave()
	if ctx.Err() != nil {
		err = jobs.Store.Update(save, "snapshot", claim.Id, func(r *storepkg.StoredRecord) error {
			if r.Attempt != claim.Attempt || r.Status != "running" {
				return storepkg.ErrConflict
			}
			r.Status = "queued"
			r.Lease = 0
			return nil
		})
	} else {
		status, message := "ready", ""
		if work.Err() != nil {
			err = errors.New("repository processing timed out")
		}
		if err != nil {
			status, message, volumes, prefix = "failed", err.Error(), nil, ""
		}
		var commitDate string
		if !edition.Committed.IsZero() {
			commitDate = edition.Committed.Format(time.RFC3339)
		}
		omissions, marshalErr := json.Marshal(omitted)
		if marshalErr != nil {
			log.Printf("encode omissions for repository job %s: %v", claim.Id, marshalErr)
			return
		}
		err = jobs.SaveRepositoryVolumes(save, claim, volumes, status, message, len(selected), skipped, edition, commitDate, string(omissions), prefix, license)
	}
	if err != nil {
		log.Printf("save repository job %s: %v", claim.Id, err)
	}
}

func (jobs *Service) SaveRepositoryVolumes(ctx context.Context, c Claim, volumes []bookpkg.RepositoryVolume, status, message string, count, skipped int, e sourcepkg.RepositoryEdition, date, omissions, prefix string, license licensepkg.LicenseAssessment) error {
	var history []storepkg.StoredRecord
	if !c.Rebuild && status == "ready" && len(volumes) > 0 && e.Repository != "" && e.Sha != "" && !license.AutoApproved() {
		lookup, cancel := context.WithTimeout(ctx, 2*time.Second)
		var err error
		history, err = jobs.Store.ListRepository(lookup, e.Repository)
		cancel()
		if err != nil {
			log.Printf("look up prior license approvals for %s: %v", c.Id, err)
		}
	}
	return jobs.Store.Update(ctx, "snapshot", c.Id, func(r *storepkg.StoredRecord) error {
		return FinishRepositoryRender(r, c, volumes, status, message, count, skipped, e, date, omissions, prefix, license, history)
	})
}

func FinishRepositoryRender(r *storepkg.StoredRecord, c Claim, volumes []bookpkg.RepositoryVolume, status, message string, count, skipped int, e sourcepkg.RepositoryEdition, date, omissions, prefix string, license licensepkg.LicenseAssessment, history []storepkg.StoredRecord) error {
	if r.Status != "running" || r.Attempt != c.Attempt {
		return storepkg.ErrConflict
	}
	r.Options.PendingTitle = ""
	if status != "ready" && r.RebuildBackup != "" {
		var previousMessage string
		if err := json.Unmarshal([]byte(r.RebuildBackup), &previousMessage); err != nil {
			return err
		}
		r.Status = "ready"
		r.Message = previousMessage
		r.Lease = 0
		r.RebuildBackup = ""
		return nil
	}
	// In-place rebuilds keep the decision on this exact snapshot, even if
	// another print of the same revision has a newer or broader approval.
	rebuilding := r.RebuildBackup != ""
	keepReview := rebuilding && r.SHA != "" && r.SHA == e.Sha
	r.Status = status
	r.Message = message
	r.SourceFiles = count
	r.SkippedFiles = skipped
	if r.RepositoryDescription == nil {
		r.RepositoryDescription = e.Description
	}
	r.Branch = e.Branch
	r.SHA = e.Sha
	r.CommitDate = date
	r.Prefix = prefix
	if status == "ready" {
		r.Options.BookTitle = e.BookTitle
		r.Options.CoverColor = e.CoverColor
	}
	r.License = license
	if !keepReview {
		r.Reviewed = false
		r.ReviewAtCostOnly = false
		r.ReviewBasis = ""
		r.ReviewedAt = 0
	}
	r.Finished = time.Now().Unix()
	r.Lease = 0
	r.RebuildBackup = ""
	r.PrintPages = nil
	if err := json.Unmarshal([]byte(omissions), &r.Omitted); err != nil {
		return err
	}
	if !rebuilding {
		for _, prior := range history {
			if prior.Status != "ready" || !prior.Reviewed ||
				prior.ReviewBasis == "" || !JobFromRecord(prior).CanDistribute(true) ||
				prior.ReviewedAt <= r.ReviewedAt || prior.SHA != r.SHA ||
				prior.SourceFiles != r.SourceFiles || prior.Options.Mode != r.Options.Mode ||
				!slices.Equal(prior.Options.Include, r.Options.Include) ||
				!slices.Equal(prior.Options.Exclude, r.Options.Exclude) ||
				!slices.Equal(prior.Omitted, r.Omitted) || !reflect.DeepEqual(prior.License, r.License) {
				continue
			}
			r.Reviewed = true
			r.ReviewedAt = prior.ReviewedAt
			r.ReviewBasis = prior.ReviewBasis
			r.ReviewAtCostOnly = prior.ReviewAtCostOnly
		}
	}
	if r.ReviewAtCostOnly {
		r.AtCost = true
	}
	for _, v := range volumes {
		r.PrintPages = append(r.PrintPages, v.PrintPages)
	}
	return nil
}

func (jobs *Service) ClaimSnapshot(ctx context.Context, id string) (Claim, error) {
	var claimed storepkg.StoredRecord
	err := jobs.Store.Update(ctx, "snapshot", id, func(r *storepkg.StoredRecord) error {
		if r.Status != "queued" && (r.Status != "running" || r.Lease > time.Now().Unix()) {
			return storepkg.ErrConflict
		}
		r.Status = "running"
		r.Attempt++
		r.Lease = time.Now().Add(repositoryLease).Unix()
		claimed = *r
		return nil
	})
	if err != nil {
		return Claim{}, err
	}
	b, _ := json.Marshal(claimed.Options)
	return Claim{Id: claimed.ID, repository: claimed.Repository, Attempt: claimed.Attempt, branch: claimed.Branch, sha: claimed.SHA, date: claimed.CommitDate, optionsJSON: string(b), Rebuild: claimed.RebuildBackup != ""}, nil
}
