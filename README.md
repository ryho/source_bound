# Source Bound

Source Bound turns a GitHub repository or a source ZIP into printable books.
Each print run captures a specific commit or archive and lays out the selected
files as scannable text. You can download the PDFs, recover original source
files from scans, or use the sandbox checkout to test a printed order.

## Project structure

The Go executable lives in `cmd/sourcebound`. The internal packages separate
HTTP and Lambda adapters from the application services, PDF generation and
provider integrations.

| Directory | Responsibility |
| --- | --- |
| `cmd/sourcebound` | Executable entry point |
| `api/v1` | Protobuf messages and HTTP service definitions |
| `internal/app` | HTTP handlers, admin pages, Lambda dispatch and application wiring |
| `internal/snapshot` | Snapshot records, render jobs, artifact access and license review state |
| `internal/source` | GitHub and ZIP retrieval |
| `internal/edition` | Source edition selection and configuration |
| `internal/license` | License analysis and approval criteria |
| `internal/book` | Interior layout, volume planning and scan recovery |
| `internal/cover` | Library Edition covers, ornaments and hardcover conversion |
| `internal/checkout` | Stripe configuration, sessions, signature verification and tax |
| `internal/printing` | Print options, price calculation and shared shipping types |
| `internal/fulfillment` | Lulu integration, paid order processing and reconciliation |
| `internal/store` | DynamoDB records and artifact storage |
| `internal/aws` | AWS settings and notifications |
| `site/`, `web/`, `assets/` | Browser assets, admin templates and embedded fonts |

The core packages do not depend on the HTTP application. Both local serving
and Lambda run through the same application, and the protobuf contract remains
the source of HTTP route definitions. The application wires together
`snapshot.Service`, `checkout.Service`, and `fulfillment.Service`. Keep focused
unit tests beside the package they exercise; HTTP, Lambda, and cross-service
integration tests live in `internal/app`. Run tests from the repository root
with `go test ./...`.

## Run locally

You’ll need Go 1.26 or later and DynamoDB Local. In one terminal, from the
repository root, start DynamoDB Local with persistent storage:

```sh
mkdir -p .sourcebound/dynamodb
dynamodb-local -sharedDb -dbPath .sourcebound/dynamodb -port 8000
```

In another terminal, run the Go server:

```sh
export SOURCEBOUND_DYNAMODB_ENDPOINT=http://127.0.0.1:8000
export SOURCEBOUND_DYNAMODB_TABLE=sourcebound
export SOURCEBOUND_ARTIFACT_DIR=.sourcebound/artifacts
go run ./cmd/sourcebound serve 127.0.0.1:8098
```

Open [localhost:8098](http://127.0.0.1:8098/). The server creates the local
table and stores generated PDFs in the artifact directory. Local development
uses DynamoDB Local without AWS credentials. See [DynamoDB setup](DYNAMODB.md)
for storage and integration test details.

## Generate a book

1. Enter a public GitHub repository URL or a direct ZIP file URL.
2. On the repository page, pick **Source Edition** for source code and
   essential documentation, or **Full Repository** for all printable files.
   Source Edition supports path overrides.
3. Choose **Generate PDFs**. When the snapshot is ready and cleared for
   distribution, download the interior and cover for each volume.

The repository page keeps a history of print runs. New runs on GitHub capture
the selected commit. ZIP runs record the archive’s SHA-256. Large editions are
split into volumes, each with a calibration page and table of contents.

### License review

The renderer checks the repository’s license material and includes relevant
license text and notices in the book. When license enforcement is enabled,
snapshots awaiting review are blocked from public downloads and checkout.
Automatic approval requires one recognized root license from the print allowlist,
an exact match (or an accepted license heading), compatible scoped licenses and
file declarations, and the required notices in the rendered volumes. Unknown,
modified, or conflicting terms require manual review. A manual approval must
record the permission basis and its distribution scope.
A matching manually approved snapshot can pass review on a later print run
when the repository, commit or archive hash, file selection, and assessment
match. Any at-cost restriction carries over.

To enable the local [admin page](http://127.0.0.1:8098/admin/), set
`SOURCEBOUND_ADMIN_PASSWORD` to a password of at least 20 characters before
starting the server. The admin page links to license reviews, print orders,
and the featured prints editor. Set `SOURCEBOUND_ENFORCE_LICENSE=true` locally
to exercise the distribution gate.

## Recover files from scans

Scan full pages upright at 300 DPI in grayscale. Start with the calibration
page, then add the relevant table of contents pages in printed order, followed
by all source pages for the files you want to recover. Include pages from
every volume spanned by a file. Name the scans in that order for the homepage
uploader, which accepts PNG and JPEG, up to **10 scans and 4 MiB total**.

Recovery verifies each file against its printed SHA-256 and downloads a ZIP
with the original repository paths.

### Build the recovery CLI

Run this from the repository root with Go 1.26 or later:

```sh
go build -o sourcebound ./cmd/sourcebound
./sourcebound recover-book --zip recovered.zip calibration.png contents.png scan-1.png scan-2.png
```

Use the CLI for larger batches.

## Printing and payment tests

Checkout lets buyers choose volumes, quantities, binding, cover finish, and
shipping. The current integration uses Stripe test mode and Lulu sandbox.
Follow the [checkout guide](CHECKOUT.md) for quoting, pricing, and fulfillment,
and the [serverless deployment guide](deploy/aws/SERVERLESS.md#sandbox-credential-bundle)
for configuring sandbox credentials on AWS.

## Deploy to AWS

The serverless stack uses CloudFront, S3, API Gateway, Lambda, and DynamoDB.
`site/` is the static frontend for both CloudFront and the local Go server.
The AWS stack serves API requests and protected admin pages separately from the
static files.

For existing stacks, select the environment explicitly. A full deploy builds
the Lambda package, updates the stack, then publishes the site. Add
`--static` to only sync the site and invalidate CloudFront.

```sh
./deploy.sh staging
./deploy.sh staging --static
./deploy.sh production
./deploy.sh production --static
./deploy.sh both
./deploy.sh both --static
```

With `both`, staging runs first. Production starts only after staging succeeds.
A full deploy reuses the same Lambda build for both stacks.

Use an AWS profile authorized for the selected stacks. See the
[serverless deployment guide](deploy/aws/SERVERLESS.md) for initial setup and
[production settings](deploy/aws/LIVE.md) for live payments and notifications.

## Test changes

```sh
go test -tags lambda.norpc ./...
SOURCEBOUND_TEST_DYNAMODB_ENDPOINT=http://127.0.0.1:8000 go test -tags lambda.norpc ./...
```

The second command includes DynamoDB integration tests and uses the
`sourcebound-tests` table. Install Poppler to run the PDF rasterization and
scan recovery tests.
