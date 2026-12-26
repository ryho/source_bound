package main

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
)

type repositoryJobs struct {
	store          *dynamoStore
	artifacts      artifactStorage
	github         *http.Client
	checkout       *checkoutConfig
	adminPassword  string
	enforceLicense bool
}
type repositoryJob struct {
	id, repository, status, message           string
	branch, commitSHA, commitDate             string
	createdAt                                 int64
	finishedAt                                optionalTimestamp
	sourceFiles, skippedFiles                 int
	options                                   editionOptions
	omitted                                   []string
	volumePages                               []int
	printPages                                []int
	printFileCount                            int
	artifactPrefix                            string
	license                                   licenseAssessment
	licenseReviewed, atCost, reviewAtCostOnly bool
	reviewBasis                               string
}
type repositoryClaim struct {
	id, repository                 string
	attempt                        int64
	branch, sha, date, optionsJSON string
	rebuild                        bool
}

const (
	repositoryJobTimeout = 60 * time.Second
	repositoryLease      = 90 * time.Second
)

func jobFromRecord(r storedRecord) repositoryJob {
	return repositoryJob{id: r.ID, repository: r.Repository, status: r.Status, message: r.Message, branch: r.Branch, commitSHA: r.SHA, commitDate: r.CommitDate, createdAt: r.Created, finishedAt: optionalTimestamp{Int64: r.Finished, Valid: r.Finished > 0}, sourceFiles: r.SourceFiles, skippedFiles: r.SkippedFiles, options: r.Options, omitted: r.Omitted, volumePages: r.PrintPages, printPages: r.PrintPages, printFileCount: len(r.PrintPages), artifactPrefix: r.Prefix, license: r.License, licenseReviewed: r.Reviewed, atCost: r.AtCost, reviewAtCostOnly: r.ReviewAtCostOnly, reviewBasis: r.ReviewBasis}
}
func (jobs *repositoryJobs) create(ctx context.Context, e repositoryEdition, o editionOptions) (repositoryJob, error) {
	r := storedRecord{ID: rand.Text(), Kind: "snapshot", Repository: e.repository, Status: "queued", Branch: e.branch, SHA: e.sha, Created: time.Now().Unix(), Options: o}
	if !e.committed.IsZero() {
		r.CommitDate = e.committed.Format(time.RFC3339)
	}
	err := jobs.store.put(ctx, &r)
	return jobFromRecord(r), err
}
func (jobs *repositoryJobs) find(ctx context.Context, id string) (repositoryJob, error) {
	r, err := jobs.store.get(ctx, "snapshot", id)
	return jobFromRecord(r), err
}
func (jobs *repositoryJobs) claim(ctx context.Context) (repositoryClaim, error) {
	rows, err := jobs.store.listWork(ctx, "render")
	if err != nil {
		return repositoryClaim{}, err
	}
	running, e := jobs.store.listWork(ctx, "running")
	if e != nil {
		return repositoryClaim{}, e
	}
	for _, r := range running {
		if r.Lease <= time.Now().Unix() {
			rows = append(rows, r)
		}
	}
	for _, candidate := range rows {
		claim, err := jobs.claimSnapshot(ctx, candidate.ID)
		if errors.Is(err, errConflict) {
			continue
		}
		return claim, err
	}
	return repositoryClaim{}, errNotFound
}
func (jobs *repositoryJobs) run(ctx context.Context, client *http.Client) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		claim, err := jobs.claim(ctx)
		if err == nil {
			jobs.process(ctx, client, claim)
			continue
		}
		if !errors.Is(err, errNotFound) && ctx.Err() == nil {
			log.Printf("claim repository job: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (jobs *repositoryJobs) process(ctx context.Context, client *http.Client, claim repositoryClaim) {
	work, cancel := context.WithTimeout(ctx, repositoryJobTimeout)
	defer cancel()
	edition := repositoryEdition{repository: claim.repository, branch: claim.branch, sha: claim.sha}
	var err error
	archive, isZip := zipSource(claim.repository)
	if !isZip && claim.sha == "" {
		edition, err = resolveRepositoryEdition(work, client, claim.repository)
	} else if !isZip {
		edition.committed, err = time.Parse(time.RFC3339, claim.date)
	}
	var files, selected []sourceFile
	var license licenseAssessment
	var skipped int
	var volumes []repositoryVolume
	var options editionOptions
	var omitted []string
	if err == nil {
		err = json.Unmarshal([]byte(claim.optionsJSON), &options)
	}
	if err == nil {
		if isZip {
			files, skipped, edition.sha, err = fetchZipSource(work, archive)
			edition.committed = time.Now().UTC()
		} else {
			files, skipped, err = fetchRepository(work, client, edition)
		}
	}
	if err == nil {
		selected, omitted, err = selectEditionFiles(files, options)
	}
	if err == nil {
		edition.mode = options.Mode
		edition.coverColor = options.CoverColor
		if edition.coverColor == "" {
			edition.coverColor = defaultCoverColor
		}
		license = assessRepositoryLicense(files, selected)
		edition.repeatReadme = license.Status == licenseMissing
		notices := repositoryNotices(files, selected)
		volumes, err = renderRepositoryVolumes(work, selected, &edition, notices)
		license.NoticesIncluded = notices.hasContent() && err == nil
	}
	prefix := ""
	if err == nil && jobs.artifacts != nil {
		prefix = fmt.Sprintf("snapshots/%s/attempt-%d", claim.id, claim.attempt)
		err = jobs.uploadArtifacts(work, prefix, volumes)
	}
	save, cancelSave := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelSave()
	if ctx.Err() != nil {
		err = jobs.store.update(save, "snapshot", claim.id, func(r *storedRecord) error {
			if r.Attempt != claim.attempt || r.Status != "running" {
				return errConflict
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
		if !edition.committed.IsZero() {
			commitDate = edition.committed.Format(time.RFC3339)
		}
		omissions, marshalErr := json.Marshal(omitted)
		if marshalErr != nil {
			log.Printf("encode omissions for repository job %s: %v", claim.id, marshalErr)
			return
		}
		err = jobs.saveRepositoryVolumes(save, claim, volumes, status, message, len(selected), skipped, edition, commitDate, string(omissions), prefix, license)
	}
	if err != nil {
		log.Printf("save repository job %s: %v", claim.id, err)
	}
}

func (jobs *repositoryJobs) saveRepositoryVolumes(ctx context.Context, c repositoryClaim, volumes []repositoryVolume, status, message string, count, skipped int, e repositoryEdition, date, omissions, prefix string, license licenseAssessment) error {
	var history []storedRecord
	if !c.rebuild && status == "ready" && len(volumes) > 0 && e.repository != "" && e.sha != "" && !license.autoApproved() {
		lookup, cancel := context.WithTimeout(ctx, 2*time.Second)
		var err error
		history, err = jobs.store.listRepository(lookup, e.repository)
		cancel()
		if err != nil {
			log.Printf("look up prior license approvals for %s: %v", c.id, err)
		}
	}
	return jobs.store.update(ctx, "snapshot", c.id, func(r *storedRecord) error {
		return finishRepositoryRender(r, c, volumes, status, message, count, skipped, e, date, omissions, prefix, license, history)
	})
}

func finishRepositoryRender(r *storedRecord, c repositoryClaim, volumes []repositoryVolume, status, message string, count, skipped int, e repositoryEdition, date, omissions, prefix string, license licenseAssessment, history []storedRecord) error {
	if r.Status != "running" || r.Attempt != c.attempt {
		return errConflict
	}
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
	keepReview := rebuilding && r.SHA != "" && r.SHA == e.sha
	r.Status = status
	r.Message = message
	r.SourceFiles = count
	r.SkippedFiles = skipped
	r.Branch = e.branch
	r.SHA = e.sha
	r.CommitDate = date
	r.Prefix = prefix
	if status == "ready" {
		r.Options.CoverColor = e.coverColor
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
				prior.ReviewBasis == "" || !jobFromRecord(prior).canDistribute(true) ||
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
		r.PrintPages = append(r.PrintPages, v.printPages)
	}
	return nil
}

func (jobs *repositoryJobs) claimSnapshot(ctx context.Context, id string) (repositoryClaim, error) {
	var claimed storedRecord
	err := jobs.store.update(ctx, "snapshot", id, func(r *storedRecord) error {
		if r.Status != "queued" && (r.Status != "running" || r.Lease > time.Now().Unix()) {
			return errConflict
		}
		r.Status = "running"
		r.Attempt++
		r.Lease = time.Now().Add(repositoryLease).Unix()
		claimed = *r
		return nil
	})
	if err != nil {
		return repositoryClaim{}, err
	}
	b, _ := json.Marshal(claimed.Options)
	return repositoryClaim{id: claimed.ID, repository: claimed.Repository, attempt: claimed.Attempt, branch: claimed.Branch, sha: claimed.SHA, date: claimed.CommitDate, optionsJSON: string(b), rebuild: claimed.RebuildBackup != ""}, nil
}
