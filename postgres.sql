CREATE TABLE IF NOT EXISTS repository_jobs (
    id TEXT PRIMARY KEY,
    sequence_id BIGINT GENERATED ALWAYS AS IDENTITY,
    repository TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'ready', 'failed')),
    message TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL DEFAULT (floor(extract(epoch from statement_timestamp()))::bigint),
    finished_at BIGINT,
    lease_until BIGINT,
    attempt BIGINT NOT NULL DEFAULT 0,
    source_files INTEGER NOT NULL DEFAULT 0,
    skipped_files INTEGER NOT NULL DEFAULT 0,
    pdf BYTEA,
    branch TEXT NOT NULL DEFAULT '',
    commit_sha TEXT NOT NULL DEFAULT '',
    commit_date TEXT NOT NULL DEFAULT '',
    edition_options TEXT NOT NULL DEFAULT '{"mode":"full"}',
    omissions TEXT NOT NULL DEFAULT '[]',
    artifact_prefix TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS repository_queue ON repository_jobs (status, created_at, sequence_id);
CREATE INDEX IF NOT EXISTS repository_slug ON repository_jobs (lower(repository), created_at, sequence_id);

CREATE TABLE IF NOT EXISTS repository_volumes (
    repository_id TEXT NOT NULL REFERENCES repository_jobs(id),
    number INTEGER NOT NULL,
    pages INTEGER NOT NULL,
    pdf BYTEA NOT NULL,
    PRIMARY KEY (repository_id, number)
);

CREATE TABLE IF NOT EXISTS repository_print_files (
    repository_id TEXT NOT NULL REFERENCES repository_jobs(id),
    number INTEGER NOT NULL,
    pages INTEGER NOT NULL,
    package_id TEXT NOT NULL,
    interior BYTEA NOT NULL,
    cover BYTEA NOT NULL,
    PRIMARY KEY (repository_id, number)
);

CREATE TABLE IF NOT EXISTS print_orders (
    id TEXT PRIMARY KEY,
    repository_id TEXT NOT NULL REFERENCES repository_jobs(id),
    amount_cents BIGINT NOT NULL,
    stripe_session_id TEXT UNIQUE,
    created_at BIGINT NOT NULL DEFAULT (floor(extract(epoch from statement_timestamp()))::bigint),
    paid_at BIGINT,
    tax_cents BIGINT,
    total_cents BIGINT,
    lulu_status TEXT CHECK (lulu_status IN ('awaiting_payment', 'submitting', 'submitted', 'needs_review')),
    lulu_job_id BIGINT,
    volumes TEXT NOT NULL DEFAULT '[]',
    lulu_package TEXT NOT NULL DEFAULT ''
);

-- The advisory lock in openPostgresRepositoryJobs serializes this migration.
ALTER TABLE print_orders ADD COLUMN IF NOT EXISTS shipping_cents BIGINT NOT NULL DEFAULT 0;
ALTER TABLE print_orders ADD COLUMN IF NOT EXISTS quote_cost_cents BIGINT;
ALTER TABLE print_orders ADD COLUMN IF NOT EXISTS quoted_destination TEXT NOT NULL DEFAULT '';
ALTER TABLE print_orders ADD COLUMN IF NOT EXISTS lulu_vendor_status TEXT NOT NULL DEFAULT '';
ALTER TABLE print_orders ADD COLUMN IF NOT EXISTS lulu_refresh_at BIGINT NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS fulfillment_queue (
    order_id TEXT PRIMARY KEY REFERENCES print_orders(id),
    address TEXT NOT NULL,
    claim_until BIGINT
);
UPDATE print_orders SET lulu_status = 'needs_review'
WHERE paid_at IS NOT NULL AND lulu_status IN ('submitting', 'awaiting_payment')
  AND NOT EXISTS (SELECT 1 FROM fulfillment_queue WHERE order_id = print_orders.id);

ALTER TABLE repository_jobs ADD COLUMN IF NOT EXISTS license_assessment TEXT NOT NULL DEFAULT '{}';
ALTER TABLE repository_jobs ADD COLUMN IF NOT EXISTS license_reviewed_at BIGINT;
