package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

type repositoryJobs struct {
	db             *repositoryDB
	artifacts      artifactStorage
	github         *http.Client
	checkout       *checkoutConfig
	adminPassword  string
	enforceLicense bool
}

type repositoryJob struct {
	id, repository, status, message string
	branch, commitSHA, commitDate   string
	createdAt                       int64
	finishedAt                      sql.NullInt64
	sourceFiles, skippedFiles       int
	options                         editionOptions
	omitted                         []string
	volumePages                     []int
	printFileCount                  int
	artifactPrefix                  string
	license                         licenseAssessment
	licenseReviewed                 bool
}

type repositoryClaim struct {
	id, repository    string
	attempt           int64
	branch, sha, date string
	optionsJSON       string
}

const (
	repositoryJobTimeout = 60 * time.Second
	repositoryLease      = 90 * time.Second
)

func openRepositoryJobs(filename string) (*repositoryJobs, error) {
	absolute, err := filepath.Abs(filename)
	if err != nil {
		return nil, err
	}
	dsn := url.URL{Scheme: "file", Path: filepath.ToSlash(absolute)}
	dsn.RawQuery = url.Values{"_pragma": {"busy_timeout(5000)"}, "_txlock": {"immediate"}}.Encode()
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("PRAGMA journal_mode = WAL"); err == nil {
		err = migrateRepositoryJobs(db)
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize SQLite: %w", err)
	}
	return &repositoryJobs{db: &repositoryDB{DB: db}, github: githubArchiveClient()}, nil
}

const initialRepositorySchema = `
		CREATE TABLE IF NOT EXISTS repository_jobs (
			id TEXT PRIMARY KEY,
			repository TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'queued'
				CHECK (status IN ('queued', 'running', 'ready', 'failed')),
			message TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL DEFAULT (unixepoch()),
			finished_at INTEGER,
			lease_until INTEGER,
			attempt INTEGER NOT NULL DEFAULT 0,
			source_files INTEGER NOT NULL DEFAULT 0,
			skipped_files INTEGER NOT NULL DEFAULT 0,
			pdf BLOB
		);
		CREATE INDEX IF NOT EXISTS repository_queue
			ON repository_jobs (status, created_at);`

func migrateRepositoryJobs(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == 0 {
		if _, err := tx.Exec(initialRepositorySchema); err != nil {
			return err
		}
		if _, err := tx.Exec(`
			ALTER TABLE repository_jobs ADD COLUMN branch TEXT NOT NULL DEFAULT '';
			ALTER TABLE repository_jobs ADD COLUMN commit_sha TEXT NOT NULL DEFAULT '';
			ALTER TABLE repository_jobs ADD COLUMN commit_date TEXT NOT NULL DEFAULT '';
			PRAGMA user_version = 1;`); err != nil {
			return err
		}
	}
	if version < 2 {
		if _, err := tx.Exec(`
			ALTER TABLE repository_jobs ADD COLUMN edition_options TEXT NOT NULL DEFAULT '{"mode":"full"}';
			ALTER TABLE repository_jobs ADD COLUMN omissions TEXT NOT NULL DEFAULT '[]';
			PRAGMA user_version = 2;`); err != nil {
			return err
		}
	}
	if version < 3 {
		if _, err := tx.Exec(`
			CREATE TABLE IF NOT EXISTS print_orders (
				id TEXT PRIMARY KEY,
				repository_id TEXT NOT NULL REFERENCES repository_jobs(id),
				amount_cents INTEGER NOT NULL,
				stripe_session_id TEXT UNIQUE,
				created_at INTEGER NOT NULL DEFAULT (unixepoch()),
				paid_at INTEGER
			);
			PRAGMA user_version = 3;`); err != nil {
			return err
		}
	}
	if version < 4 {
		if _, err := tx.Exec(`
			ALTER TABLE print_orders ADD COLUMN tax_cents INTEGER;
			ALTER TABLE print_orders ADD COLUMN total_cents INTEGER;
			UPDATE print_orders SET tax_cents = 0, total_cents = amount_cents WHERE paid_at IS NOT NULL;
			PRAGMA user_version = 4;`); err != nil {
			return err
		}
	}
	if version < 5 {
		if _, err := tx.Exec(`
			ALTER TABLE print_orders ADD COLUMN lulu_status TEXT
				CHECK (lulu_status IN ('awaiting_payment', 'submitting', 'submitted', 'needs_review'));
			ALTER TABLE print_orders ADD COLUMN lulu_job_id INTEGER;
			PRAGMA user_version = 5;`); err != nil {
			return err
		}
	}
	if version < 6 {
		if _, err := tx.Exec(`
			CREATE TABLE repository_volumes (
				repository_id TEXT NOT NULL REFERENCES repository_jobs(id),
				number INTEGER NOT NULL,
				pages INTEGER NOT NULL,
				pdf BLOB NOT NULL,
				PRIMARY KEY (repository_id, number)
			);
			PRAGMA user_version = 6;`); err != nil {
			return err
		}
	}
	if version < 7 {
		if _, err := tx.Exec(`
			ALTER TABLE print_orders ADD COLUMN volumes TEXT NOT NULL DEFAULT '[]';
			PRAGMA user_version = 7;`); err != nil {
			return err
		}
	}
	if version < 8 {
		if _, err := tx.Exec(`
			CREATE TABLE repository_print_files (
				repository_id TEXT NOT NULL REFERENCES repository_jobs(id),
				number INTEGER NOT NULL,
				pages INTEGER NOT NULL,
				package_id TEXT NOT NULL,
				interior BLOB NOT NULL,
				cover BLOB NOT NULL,
				PRIMARY KEY (repository_id, number)
			);
			ALTER TABLE print_orders ADD COLUMN lulu_package TEXT NOT NULL DEFAULT '';
			PRAGMA user_version = 8;`); err != nil {
			return err
		}
	}
	if version < 9 {
		if _, err := tx.Exec(`
			ALTER TABLE repository_jobs ADD COLUMN artifact_prefix TEXT NOT NULL DEFAULT '';
			PRAGMA user_version = 9;`); err != nil {
			return err
		}
	}
	if version < 10 {
		if _, err := tx.Exec(`
			ALTER TABLE print_orders ADD COLUMN shipping_cents INTEGER NOT NULL DEFAULT 0;
			ALTER TABLE print_orders ADD COLUMN quote_cost_cents INTEGER;
			ALTER TABLE print_orders ADD COLUMN quoted_destination TEXT NOT NULL DEFAULT '';
			ALTER TABLE print_orders ADD COLUMN lulu_vendor_status TEXT NOT NULL DEFAULT '';
			ALTER TABLE print_orders ADD COLUMN lulu_refresh_at INTEGER NOT NULL DEFAULT 0;
			CREATE TABLE fulfillment_queue (
				order_id TEXT PRIMARY KEY REFERENCES print_orders(id),
				address TEXT NOT NULL,
				claim_until INTEGER
			);
			UPDATE print_orders SET lulu_status = 'needs_review'
			WHERE lulu_status = 'submitting' OR (lulu_status = 'awaiting_payment' AND paid_at IS NOT NULL);
			PRAGMA user_version = 10;`); err != nil {
			return err
		}
	}
	if version < 11 {
		if _, err := tx.Exec(`
			ALTER TABLE repository_jobs ADD COLUMN license_assessment TEXT NOT NULL DEFAULT '{}';
			ALTER TABLE repository_jobs ADD COLUMN license_reviewed_at INTEGER;
			PRAGMA user_version = 11;`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (jobs *repositoryJobs) create(ctx context.Context, edition repositoryEdition, options editionOptions) (repositoryJob, error) {
	job := repositoryJob{id: rand.Text(), repository: edition.repository, status: "queued", branch: edition.branch, commitSHA: edition.sha, options: options}
	if !edition.committed.IsZero() {
		job.commitDate = edition.committed.Format(time.RFC3339)
	}
	encoded, err := json.Marshal(options)
	if err != nil {
		return job, err
	}
	err = jobs.db.QueryRowContext(ctx, `
		INSERT INTO repository_jobs (id, repository, branch, commit_sha, commit_date, edition_options)
		VALUES (?, ?, ?, ?, ?, ?) RETURNING created_at`,
		job.id, job.repository, job.branch, job.commitSHA, job.commitDate, string(encoded)).Scan(&job.createdAt)
	return job, err
}

func (jobs *repositoryJobs) find(ctx context.Context, id string) (repositoryJob, error) {
	job := repositoryJob{id: id}
	var settings, omissions, license string
	err := jobs.db.QueryRowContext(ctx, `
		SELECT repository, status, message, created_at, finished_at, source_files, skipped_files,
		       branch, commit_sha, commit_date, edition_options, omissions,
		       artifact_prefix, license_assessment, license_reviewed_at IS NOT NULL, (SELECT count(*) FROM repository_print_files WHERE repository_id = repository_jobs.id AND package_id = ?)
		FROM repository_jobs WHERE id = ?`, paperbackPackage, id).Scan(
		&job.repository, &job.status, &job.message, &job.createdAt, &job.finishedAt, &job.sourceFiles, &job.skippedFiles,
		&job.branch, &job.commitSHA, &job.commitDate, &settings, &omissions, &job.artifactPrefix, &license, &job.licenseReviewed, &job.printFileCount)
	if err == nil {
		err = json.Unmarshal([]byte(settings), &job.options)
	}
	if err == nil {
		err = json.Unmarshal([]byte(omissions), &job.omitted)
	}
	if err == nil {
		err = json.Unmarshal([]byte(license), &job.license)
	}
	if err == nil && job.status == "ready" {
		rows, err := jobs.db.QueryContext(ctx, `SELECT pages FROM repository_volumes WHERE repository_id = ? ORDER BY number`, id)
		if err != nil {
			return job, err
		}
		defer rows.Close()
		for rows.Next() {
			var pages int
			if err := rows.Scan(&pages); err != nil {
				return job, err
			}
			job.volumePages = append(job.volumePages, pages)
		}
		return job, rows.Err()
	}
	return job, err
}

func (jobs *repositoryJobs) pdf(ctx context.Context, id string) (string, []byte, error) {
	var repository, prefix string
	var pdf []byte
	err := jobs.db.QueryRowContext(ctx, `
		SELECT repository, pdf, artifact_prefix FROM repository_jobs
		WHERE id = ? AND status = 'ready'
		  AND NOT EXISTS (SELECT 1 FROM repository_volumes WHERE repository_id = repository_jobs.id)
		  AND (pdf IS NOT NULL OR artifact_prefix <> '')`, id).Scan(&repository, &pdf, &prefix)
	if err != nil {
		return "", nil, err
	}
	pdf, err = jobs.readArtifact(ctx, prefix, 1, "download", pdf)
	return repository, pdf, err
}

func (jobs *repositoryJobs) volumePDF(ctx context.Context, id string, number int) (string, []byte, error) {
	var repository, prefix string
	var pdf []byte
	err := jobs.db.QueryRowContext(ctx, `
		SELECT repository_jobs.repository, repository_volumes.pdf, repository_jobs.artifact_prefix
		FROM repository_volumes JOIN repository_jobs ON repository_jobs.id = repository_volumes.repository_id
		WHERE repository_id = ? AND number = ? AND status = 'ready'`, id, number).Scan(&repository, &pdf, &prefix)
	if err != nil {
		return "", nil, err
	}
	pdf, err = jobs.readArtifact(ctx, prefix, number, "download", pdf)
	return repository, pdf, err
}

func (jobs *repositoryJobs) claim(ctx context.Context) (repositoryClaim, error) {
	var claim repositoryClaim
	lock := ""
	if jobs.db.postgres {
		lock = " FOR UPDATE SKIP LOCKED"
	}
	err := jobs.db.QueryRowContext(ctx, `
		UPDATE repository_jobs
		SET status = 'running', lease_until = unixepoch() + ?, attempt = attempt + 1
		WHERE id = (
			SELECT id FROM repository_jobs
			WHERE status = 'queued' OR (status = 'running' AND lease_until <= unixepoch())
			ORDER BY created_at, rowid LIMIT 1`+lock+`
		)
		RETURNING id, repository, attempt, branch, commit_sha, commit_date, edition_options`, int64(repositoryLease/time.Second)).Scan(
		&claim.id, &claim.repository, &claim.attempt, &claim.branch, &claim.sha, &claim.date, &claim.optionsJSON)
	return claim, err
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
		if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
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
	if claim.sha == "" {
		edition, err = resolveRepositoryEdition(work, client, claim.repository)
	} else {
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
		files, skipped, err = fetchRepository(work, client, edition)
	}
	if err == nil {
		selected, omitted, err = selectEditionFiles(files, options)
	}
	if err == nil {
		edition.mode = options.Mode
		license = assessRepositoryLicense(files, selected)
		var appendix [][]string
		appendix, err = repositoryNotices(files, selected)
		if err == nil {
			volumes, err = renderRepositoryVolumes(work, selected, &edition, appendix)
			license.NoticesIncluded = len(appendix) > 0 && err == nil
		}
	}
	prefix := ""
	if err == nil && jobs.artifacts != nil {
		prefix = fmt.Sprintf("snapshots/%s/attempt-%d", claim.id, claim.attempt)
		err = jobs.uploadArtifacts(work, prefix, volumes)
	}
	save, cancelSave := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelSave()
	if ctx.Err() != nil {
		_, err = jobs.db.ExecContext(save, `
			UPDATE repository_jobs SET status = 'queued', lease_until = NULL
			WHERE id = ? AND attempt = ? AND status = 'running'`, claim.id, claim.attempt)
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

func (jobs *repositoryJobs) saveRepositoryVolumes(ctx context.Context, claim repositoryClaim, volumes []repositoryVolume, status, message string, fileCount, skipped int, edition repositoryEdition, commitDate, omissions, prefix string, assessment licenseAssessment) error {
	license, err := json.Marshal(assessment)
	if err != nil {
		return err
	}
	tx, err := jobs.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var pdf []byte
	if len(volumes) == 1 && prefix == "" {
		pdf = volumes[0].pdf
	}
	// Publish all artifacts together, only for the worker that owns this attempt.
	result, err := tx.ExecContext(ctx, jobs.db.bind(`
			UPDATE repository_jobs
			SET status = ?, message = ?, pdf = ?, source_files = ?, skipped_files = ?,
			    branch = ?, commit_sha = ?, commit_date = ?, omissions = ?,
			    finished_at = unixepoch(), lease_until = NULL, artifact_prefix = ?, license_assessment = ?, license_reviewed_at = NULL
			WHERE id = ? AND attempt = ? AND status = 'running'`),
		status, message, pdf, fileCount, skipped, edition.branch, edition.sha, commitDate, omissions, prefix, string(license), claim.id, claim.attempt)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil || updated == 0 {
		return err
	}
	if len(volumes) > 1 {
		for i, volume := range volumes {
			data := volume.pdf
			if prefix != "" {
				data = []byte{}
			}
			if _, err := tx.ExecContext(ctx, jobs.db.bind(`INSERT INTO repository_volumes (repository_id, number, pages, pdf) VALUES (?, ?, ?, ?)`),
				claim.id, i+1, volume.pages, data); err != nil {
				return err
			}
		}
	}
	for i, volume := range volumes {
		interior, cover := volume.printInterior, volume.printCover
		if prefix != "" {
			interior, cover = []byte{}, []byte{}
		}
		if _, err := tx.ExecContext(ctx, jobs.db.bind(`
			INSERT INTO repository_print_files (repository_id, number, pages, package_id, interior, cover)
			VALUES (?, ?, ?, ?, ?, ?)`), claim.id, i+1, volume.printPages, paperbackPackage, interior, cover); err != nil {
			return err
		}
	}
	return tx.Commit()
}
