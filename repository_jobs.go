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
	db       *sql.DB
	github   *http.Client
	checkout *checkoutConfig
}

type repositoryJob struct {
	id, repository, status, message string
	branch, commitSHA, commitDate   string
	createdAt                       int64
	finishedAt                      sql.NullInt64
	sourceFiles, skippedFiles       int
	options                         editionOptions
	omitted                         []string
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
	return &repositoryJobs{db: db, github: githubArchiveClient()}, nil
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
	var settings, omissions string
	err := jobs.db.QueryRowContext(ctx, `
		SELECT repository, status, message, created_at, finished_at, source_files, skipped_files,
		       branch, commit_sha, commit_date, edition_options, omissions
		FROM repository_jobs WHERE id = ?`, id).Scan(
		&job.repository, &job.status, &job.message, &job.createdAt, &job.finishedAt, &job.sourceFiles, &job.skippedFiles,
		&job.branch, &job.commitSHA, &job.commitDate, &settings, &omissions)
	if err == nil {
		err = json.Unmarshal([]byte(settings), &job.options)
	}
	if err == nil {
		err = json.Unmarshal([]byte(omissions), &job.omitted)
	}
	return job, err
}

func (jobs *repositoryJobs) pdf(ctx context.Context, id string) (string, []byte, error) {
	var repository string
	var pdf []byte
	err := jobs.db.QueryRowContext(ctx, `
		SELECT repository, pdf FROM repository_jobs WHERE id = ? AND status = 'ready'`, id).Scan(&repository, &pdf)
	return repository, pdf, err
}

func (jobs *repositoryJobs) claim(ctx context.Context) (repositoryClaim, error) {
	var claim repositoryClaim
	err := jobs.db.QueryRowContext(ctx, `
		UPDATE repository_jobs
		SET status = 'running', lease_until = unixepoch() + ?, attempt = attempt + 1
		WHERE id = (
			SELECT id FROM repository_jobs
			WHERE status = 'queued' OR (status = 'running' AND lease_until <= unixepoch())
			ORDER BY created_at, rowid LIMIT 1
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
	var files []sourceFile
	var skipped int
	var pdf []byte
	var options editionOptions
	var omitted []string
	if err == nil {
		err = json.Unmarshal([]byte(claim.optionsJSON), &options)
	}
	if err == nil {
		files, skipped, err = fetchRepository(work, client, edition)
	}
	if err == nil {
		files, omitted, err = selectEditionFiles(files, options)
	}
	if err == nil {
		edition.mode = options.Mode
		pdf, err = renderFiles(files, &edition)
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
			status, message, pdf = "failed", err.Error(), nil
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
		// Store the artifact and state together. The claim attempt fences out
		// a worker whose lease expired and was replaced by another worker.
		_, err = jobs.db.ExecContext(save, `
			UPDATE repository_jobs
			SET status = ?, message = ?, pdf = ?, source_files = ?, skipped_files = ?,
			    branch = ?, commit_sha = ?, commit_date = ?, omissions = ?,
			    finished_at = unixepoch(), lease_until = NULL
			WHERE id = ? AND attempt = ? AND status = 'running'`,
			status, message, pdf, len(files), skipped, edition.branch, edition.sha, commitDate, string(omissions), claim.id, claim.attempt)
	}
	if err != nil {
		log.Printf("save repository job %s: %v", claim.id, err)
	}
}
