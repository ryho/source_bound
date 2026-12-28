# Source Bound API map

Source Bound has 31 explicit HTTP operations with all features enabled. This count
excludes static files, HEAD on GET routes, CORS preflight and automatic redirects.
[SourceBound](api/v1/service.proto) defines each RPC, request, response and HTTP
pattern. [Public messages](api/v1/sourcebound.proto) include the snapshot,
history, contact, pricing and order types. The Go server reads the custom
`(http)` method option when registering [core](internal/app/api.go) and [repository](internal/app/repository_http.go)
handlers. Lambda and local development share this router. No gRPC listener is
required. Generated gRPC clients cannot call these HTTP routes directly.

This guide describes the checked-out code. A deployment can expose fewer routes.

## Changing the contract

Edit the proto files, regenerate from the repository root with `protoc` and
`protoc-gen-go` on PATH, and run the service tests.

```sh
protoc --go_out=. --go_opt=paths=source_relative api/v1/*.proto
go test ./...
```

Register new operations by RPC name. The service route test checks the full
configuration. Keep the frontend and backend in sync when changing JSON fields.
Path and query fields come from the URL. Form fields use proto snake_case names.
The HTTP handlers retain status codes, authentication, multipart uploads,
streamed downloads, HTML and redirects. Webhook handlers verify signatures
against the original bytes before decoding provider JSON.

## What the IDs mean

| Identifier | Identifies | Where it comes from |
| --- | --- | --- |
| Source URL | A public GitHub repository or HTTPS ZIP | User input |
| SHA | Git commit or SHA-256 of the fetched ZIP | GitHub lookup or ZIP processing |
| Snapshot ID | A particular print run, including file choices and cover | POST /v1/snapshots returns `id` |
| Volume number | One physical book within a snapshot, starting at 1 | Snapshot response |
| Quote ID | A private, time-limited handle to a saved price and order | Quote response |
| Order ID | One checkout, potentially for several volumes and copies | Order confirmation URL |
| Order view token | Private access to the buyer's status page | Confirmation URL fragment, sent as a bearer token |

The same commit can have multiple snapshots. In a path such as
`/v1/snapshots/{id}`, the ID identifies the **snapshot**. For a list of
snapshots, query `/v1/prints` by source URL. A manual rebuild replaces PDFs
under an existing ID. Keep the revision and edition settings if you need to
identify exactly what was printed.

## Try the snapshot API locally

Start the local service as described in [README.md](README.md). These commands
use curl and jq. The first two requests only read data.

```sh
base=http://127.0.0.1:8098
repo=https://github.com/ryho/source_bound
curl -fsSG "$base/v1/prints" --data-urlencode "repository=$repo" | jq .
lookup=$(curl -fsSG "$base/v1/repositories/lookup" --data-urlencode "url=$repo")
echo "$lookup" | jq '{branch,currentSha,snapshot:.snapshot.id}'
```

The next request creates a snapshot. Only run it if you want a new print run.
The GitHub example pins the commit observed above. For a ZIP, omit `expectedSha`.

```sh
payload=$(echo "$lookup" | jq -e 'select(.currentSha) | {repositoryUrl,expectedSha:.currentSha,edition:"source",coverColor:"forest"}') &&
id=$(curl -fsS "$base/v1/snapshots" -H 'Content-Type: application/json' -d "$payload" | jq -er .id) &&
echo "$id"
```

Repeat the following GET every few seconds until status is `ready` or `failed`.
A ready book can still require license review. Inspect the volume URLs before downloading.

```sh
curl -fsS "$base/v1/snapshots/$id" | jq '{status,error,licenseStatus,licenseMessage,volumes}'
```

For an approved volume, follow redirects to the PDF. Keep the application URL
as your durable link because the S3 destination expires.

```sh
curl -fL "$base/repositories/$id/print-files/1/interior.pdf" -o volume-1.pdf
```

## Discovery and printing

| Method | Path | Behavior |
| --- | --- | --- |
| GET | `/v1/featured` | Returns `{"prints": [...]}`, an ordered list of available, approved featured snapshots with display copy. Add `?covers=true` to include first-volume cover previews. |
| GET | `/v1/prints` | Query `repository` with the source URL. Returns repository history, including statuses and review flags. |
| GET | `/v1/repositories/about` | Query `url` with a GitHub URL. Returns the description. |
| GET | `/v1/repositories/lookup` | Query `url`. GitHub returns branch, SHA, date, first ornament path and an optional ready snapshot. ZIP returns the normalized URL only. |
| POST | `/v1/snapshots` | Queue a new render. Returns 202 with the job and a Location header pointing to its HTML page. |
| GET | `/v1/snapshots/{id}` | Job status, revision, edition, omissions, volumes and license information. |
| GET | `/v1/snapshots/{id}/view` | Returns the snapshot under `job` alongside `licenseReviewRequired`, `checkoutAvailable`, page counts and an eligible cover preview. |
| POST | `/v1/snapshots/{id}/approval-email` | Submit JSON with `email` when the snapshot view reports `approvalEmailAvailable`. Returns 204 for a new or duplicate request. The address is removed after the approval notice is sent. |
| GET | `/repositories/{id}/print-files/{number}/{file}` | Download a PDF directly or follow a 303 redirect. Files are `interior.pdf`, `cover.pdf`, and, once prepared, `cover-hardcover-v1.pdf`. |

**Lookup vs. history.** Lookup prefers a ready snapshot matching the current
commit and can fall back to an older ready snapshot. Compare `snapshot.commitSha`
with `currentSha` before assuming they match. History can also include failed
and pending runs.

**Submission contract.** Submit JSON, `application/proto` or
`application/protobuf` up to 4 KiB. The handler returns JSON. Omitted zero-value fields are normal in protobuf JSON.

| JSON field | Meaning |
| --- | --- |
| `repositoryUrl` | Required source URL. ZIP input is a link, not an uploaded archive. |
| `expectedSha` | Optional GitHub check. A changed head returns 409. Without it the worker resolves the revision. |
| `edition` | `source` by default, or `full` for all printable text. |
| `includePaths`, `excludePaths` | Optional arrays of repository-relative paths in the source edition only. |
| `coverColor` | `forest` by default, or `burgundy`, `midnight`, `charcoal`, `teal`, `aubergine`, `espresso`, `olive`. |

The render rate limit is 20 per source address per hour and 200 sitewide per
day. A 429 includes `Retry-After`. Submission creates a fresh ID each time.
After an uncertain response, check history before submitting again.

## Pricing, checkout and orders

| Method | Path | Behavior |
| --- | --- | --- |
| GET | `/v1/print-options` | Product IDs, labels, size, paper and maximum copies. |
| POST | `/v1/snapshots/{id}/book-estimate` | Estimate the books alone, with per-volume amounts. |
| POST | `/v1/snapshots/{id}/quote` | Price books, shipping and tax. Creates an unpaid order record and returns a private `quoteId` valid for 15 minutes. |
| POST | `/repositories/{id}/checkout` | Submit `quote_id` from the quote. Returns 303 to Stripe Checkout. The handler also supports direct checkout from selection fields. |
| GET | `/v1/orders/{id}` | Send `Authorization: Bearer <order-view-token>` for status and totals. Missing or invalid credentials return 404. |
| POST | `/v1/stripe/webhook` | Stripe-signed payment events. Verifies the event, payment mode, order and totals before recording payment. |
| POST | `/v1/lulu/webhook` | Lulu-signed job status notifications trigger a fresh lookup of the supplier job. |

Checkout routes require checkout configuration. The Lulu webhook additionally
requires Lulu configuration. Order lookup is registered independently. Estimates
and quotes require eligible print files and Lulu support. Browser checkout
requests are subject to origin checks.

The [checkout UI](site/checkout.js) uses URL-encoded form bodies. The estimate
and quote accept `selection=first`, `selection=all`, or `selection=selected`
with repeated one-based `volume` fields. Include `copies` (1–10) and
`print_option` from the catalog. The quote also takes `shipping_name`,
`shipping_phone`, `shipping_line1`, optional `shipping_line2`, `shipping_city`,
`shipping_country` (ISO alpha-2, defaults to US), `shipping_state`, `shipping_zip`
and optional `shipping_level`. The print options response lists shipping countries.
State and postal code requirements vary by destination. All prices are in USD.
Lulu must return a service for the selected address and print options.
A hardcover quote may prepare a cover using the supplier's exact dimensions.

Quote and estimate amounts are in cents. Protobuf JSON encodes these 64-bit amounts and `expiresAt` (Unix seconds) as decimal strings. The JSON response uses `quoteId`, while the
checkout form uses `quote_id`. Keep quote and order credentials out of logs.
A redirect to Stripe or a returning browser does not prove payment. The signed
Stripe event is the payment signal.

## Recovery, contact and health

| Method | Path | Behavior |
| --- | --- | --- |
| POST | `/v1/recover-book` | Multipart upload with repeated `scans` files. Send calibration first, then contents and source pages. 3–10 images, 4 MiB combined, up to 20 million pixels per image and 10,000 per side. Returns `recovered.zip`, or 422 for unreadable input. No snapshot ID required. |
| POST | `/v1/contact` | JSON with `email`, `message` (1–2,000 characters) and optional `order`. Returns 204 on success. Requires a configured contact topic. Limits are 3 per source per hour and 30 per day sitewide. |
| GET | `/healthz` | DynamoDB check. 204 on success or 503 if unavailable. Does not test Stripe, Lulu, S3 or render progress. |

## Admin

These are server-rendered HTML pages and form actions. They require a configured
admin password and HTTP Basic authentication. Submit the action-specific
`review_token` from the form with POST requests.

| Method | Path | Behavior |
| --- | --- | --- |
| GET | `/admin/` | Admin home and service build identifier. |
| GET | `/admin/featured` | Selected and available prints. |
| POST | `/admin/featured` | Add, remove, move up or down, or edit display copy for a snapshot. |
| GET | `/admin/licenses` | Review list, including featured badges. |
| GET | `/admin/licenses/{id}` | License evidence, PDFs, pricing and available actions. |
| GET | `/admin/licenses/{id}/print-files/{number}/{file}` | Inspect a print file before public approval. |
| POST | `/admin/licenses/{id}` | Record manual approval, scope and basis. |
| POST | `/admin/licenses/{id}/pricing` | Select standard or at-cost pricing subject to the approval scope. |
| POST | `/admin/licenses/{id}/rebuild` | Queue replacement PDFs under the existing ID. Same-revision rebuilds keep review settings. Changed ZIP content clears prior manual approval. |
| POST | `/admin/licenses/{id}/delete` | Delete an eligible snapshot and its artifacts. |
| GET | `/admin/orders` | Inspect fulfillment orders and review status. |
| POST | `/admin/orders/{id}/reconcile` | Look up a matching Lulu job and reconcile its state with the local order. |
| POST | `/admin/orders/lulu-webhook` | Manage the Lulu webhook subscription. This is distinct from receiving a notification. |

## Runtime boundaries

- [CloudFront and API Gateway](deploy/aws/serverless.yml) route dynamic paths to the Go API Lambda. Static pages and scripts come from S3 in AWS and the embedded file server locally.
- [Lambda event dispatch](internal/app/lambda.go) also handles DynamoDB stream records and scheduled refreshes. There is no HTTP worker endpoint. Locally, the Go server starts background workers.
- [Rendering](internal/snapshot/repository_jobs.go) reads GitHub or ZIP sources, selects files, checks licenses and writes PDF artifacts to S3 or local storage. DynamoDB holds state and artifact references.
- [Fulfillment](internal/fulfillment/fulfillment.go) processes paid orders. Stripe handles tax and hosted checkout. Lulu supplies pricing, cover dimensions, printing and shipping. Scheduled refresh runs every 30 minutes in the SAM template.
- SNS carries contact messages, render failures and order review notifications. Parameter Store supplies configured credential bundles.

JSON fields use lower camel case, including `prints`, `repositoryUrl`, `status`
and `refresh`. Many API errors have a JSON `message`, but admin pages and webhooks
can return plain text or an empty body. Check status and content type first.
