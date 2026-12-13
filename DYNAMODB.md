# DynamoDB storage

SourceBound now uses DynamoDB for snapshots, orders, license assessments and
worker state. SQLite and PostgreSQL connections are no longer used.

## Local development

Start the Homebrew installation in a terminal, keeping its database on disk:

```sh
mkdir -p .sourcebound/dynamodb
dynamodb-local -sharedDb -dbPath .sourcebound/dynamodb -port 8000
```

In another terminal, from the repository:

```sh
export SOURCEBOUND_DYNAMODB_ENDPOINT=http://127.0.0.1:8000
export SOURCEBOUND_DYNAMODB_TABLE=sourcebound
export SOURCEBOUND_ARTIFACT_DIR=.sourcebound/artifacts
go run . serve 127.0.0.1:8098
```

The local table is created automatically. Dummy credentials are supplied by the
application only when a localhost endpoint is configured. No AWS account or real
AWS credentials are needed locally. Use the same `-sharedDb` mode each time.
PDFs remain in the artifact directory across server restarts.

Existing SQL database files are untouched and are not imported automatically.
Create fresh snapshots in DynamoDB. Existing paid SQL orders must be reconciled
in the old application before retiring it.

## AWS

Leave `SOURCEBOUND_DYNAMODB_ENDPOINT` unset. Set AWS_REGION,
SOURCEBOUND_DYNAMODB_TABLE and SOURCEBOUND_S3_BUCKET. The task uses its IAM role.
The CloudFormation template in deploy/aws/staging.yml creates an on-demand table,
the `by-kind` index, and grants the task access. It no longer provisions RDS.

The table uses string partition key `pk`, plus a global secondary index
`by-kind` with string partition key `kind` and numeric sort key `created`.
Records contain JSON metadata and a numeric `version` for conditional writes.
Snapshots and orders are separate versioned items. Payment, address and
fulfillment transitions are published atomically in the order item. PDFs live
outside DynamoDB. Local Lulu fulfillment needs a public HTTPS artifact origin;
AWS uses presigned S3 URLs.

Repository history uses the by-repoKey index. Pending and active work uses the
sparse by-work index, so normal requests and worker checks no longer enumerate
all stored snapshots or orders. Admin lists still use by-kind. DynamoDB Local
automatically adds and backfills the new indexes when upgrading an older local
table. The standalone server runs local workers for development. The new
[serverless deployment](deploy/aws/SERVERLESS.md) uses Lambda and DynamoDB Streams
with no continuously running application server.

## Verification

```sh
go test ./...
SOURCEBOUND_TEST_DYNAMODB_ENDPOINT=http://127.0.0.1:8000 go test -race -run TestDynamoLifecycleAndConcurrency .
```

The integration test creates records in `sourcebound-tests`, separate from the
application table. SQL-specific test fixtures were moved to testdata/sql-legacy
as migration references; they are not active tests. The remaining rendering,
recovery and license tests continue to run.
