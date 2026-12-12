# source_bound
Takes GitHub repos and turns them into OCR-able printed books

## First milestone

This prototype prints a source file on one or more US Letter pages. Each page
includes the visible source, a character reference for the OCR reader, and
the SHA-256 of the bytes on that page. Recovery verifies the checksum before
writing the output from an upright, full-page raster scan.

Build the standalone CLI with Go 1.26 or later. The first build downloads
the Go modules. Rendering and recovery run offline using the compiled binary
and its embedded font. Install Poppler for the simulated scan and integration
tests.

```sh
go build -o sourcebound .
./sourcebound render examples/greeting.go proof.pdf
pdftoppm -singlefile -r 300 -png proof.pdf scan
./sourcebound recover scan.png recovered.go.txt
cmp examples/greeting.go recovered.go.txt
go test ./...
```

The recovery input is a raster image, such as PNG, JPEG, or TIFF. The tests
check that a scan of the original Python-generated SB1 proof still recovers
its exact bytes with the Go reader.

For a physical trial, print the PDF on US Letter at actual size, scan the whole
sheet upright at 300 DPI in grayscale, and pass the image to the same recovery
command. The pilot assumes the page edges align with the image edges. Camera
perspective and cropped or skewed scans are future work.

For a multi-page PDF, scan each page separately and recover it to its own file.
Concatenate the recovered files in printed page order, for example
`cat part-1 part-2 > recovered.go.txt`. The parts already contain any original
line endings, so join them without inserting any separators.

## HTTP API

Start the server with `./sourcebound serve`. It listens on
`127.0.0.1:8080` by default. Pass an address as the next argument to
override it. Open [the local web page](http://127.0.0.1:8080/) to queue a
GitHub repository, render a source file, or recover a scan.

### GitHub repositories

Paste a public repository URL such as `https://github.com/octocat/Hello-World`.
Choose **Look up repository** to see GitHub's current default-branch SHA and
open a saved snapshot if one exists. Choose **Take snapshot** to queue the
displayed commit and open its permalink. If the branch moved since lookup,
look it up again to review the new SHA. A background worker downloads that exact SHA
and renders the text files in path order. The PDF opens with a cover,
edition details, and a clickable table of contents showing each file's
printed page range. The PDF and job permalink show the branch, full commit
SHA, and commit date. Each submission gets its own permalink and snapshot.
Earlier PDFs remain available through the same links.

New repository books use the compact SB3 layout, with 56 rows of 96 cells
per source page. Each book has one calibration page, and the contents list
one SHA-256 per file. For recovery, scan the calibration page and every page
of the file at 300 DPI in grayscale. Use the file's SHA from the contents.

```sh
./sourcebound recover-book calibration.png FILE_SHA256 recovered.txt scan-1.png scan-2.png
```

The command orders the scans by their printed part numbers and verifies the
complete file before writing it. The web scan form and the `recover` command
handle SB1 and SB2 scans.

SQLite stores the queue and finished PDFs in `sourcebound.db` in the working
directory. Set `SOURCEBOUND_DB` to choose another path. Keep the same database
and server address to reuse permalinks after a restart. Queued jobs survive
restarts, and interrupted work is picked up again when its worker lease expires.

Repository jobs include regular UTF-8 files without NUL bytes, up to 8 MiB
of combined text and 32,768 source pages. Archives may be
up to 32 MiB compressed and 64 MiB unpacked. The detail page reports skipped
entries and any processing error.

New snapshots default to **Source edition**. It keeps runtime source, root build
manifests and exact local paths quoted in them, and reader-facing files such as
the README and license. It omits conventional test and fixture paths, CI,
contributor tooling, vendor trees, build output, root changelogs, and
supplementary docs.
Unfamiliar paths are retained. Choose **Full repository** to print all eligible
text files, or give exact include and exclude paths in **Customize included
files**. The permalink shows omitted files and their reasons. Source edition
does not enforce an 800-page target.

API submissions use `edition` (`source` or `full`), with optional
`includePaths` and `excludePaths` arrays for a source edition.

```sh
curl -i http://127.0.0.1:8080/v1/repositories \
  -H 'Content-Type: application/json' \
  -d '{"repositoryUrl":"https://github.com/octocat/Hello-World"}'
```

The response is `202 Accepted` with a `Location` header for the permalink.
The submission also accepts binary Protobuf with `application/proto`.
`GET /v1/repositories/lookup?url=...` returns the current SHA and a saved
snapshot if available. Pass that SHA as `expectedSha` in the submission to
pin the render or receive `409 Conflict` if the branch has moved.
`GET /v1/repositories/{id}` returns the job status as JSON, with a
`pdfUrl` once the job is ready.

### Single file render and scan recovery

`/v1/render` and `/v1/recover` take a `multipart/form-data` request with a
`file` part containing the original bytes. Render returns a PDF and recover
returns the original source bytes once the checksum matches.

```sh
curl --fail-with-body -F 'file=@examples/greeting.go' \
  -F 'metadata={"title":"Greeting"};type=application/json' \
  http://127.0.0.1:8080/v1/render -o proof.pdf

pdftoppm -singlefile -r 300 -png proof.pdf scan
curl --fail-with-body -F 'file=@scan.png' \
  http://127.0.0.1:8080/v1/recover -o recovered.go.txt
cmp examples/greeting.go recovered.go.txt
```

Render accepts an optional `metadata` part defined by
[`RenderMetadata`](api/v1/sourcebound.proto). Send it as ProtoJSON
(`application/json`) or binary Protobuf (`application/proto`). The page
title defaults to the uploaded filename. Metadata is limited to 4 KiB.
Scans are limited to 32 MiB, 20 million pixels, and 10,000 pixels per side.
Render accepts up to 845 KiB of source and 512 printed pages. Long lines wrap
across rows, and the rendered page count depends on the source content. Upload
and processing errors are returned as JSON using the `Error` message in the
same schema.

After editing the schema, regenerate the Go types with `protoc` and
`protoc-gen-go` on your PATH.

```sh
protoc --go_out=. --go_opt=paths=source_relative api/v1/sourcebound.proto
```

## Page formats

Coordinates are in PDF points from the top left of a 612 by 792 point page.
All machine-read rows start at x=50 with 64 cells, 8 points wide and 16 high.
The header at y=102 starts with the format ID and row count. Source rows begin
at y=136. There are at most 26 rows. The title and footer page number are for
the reader. Recovery reads one page at a time.

### SB1

Files that fit the original single-page layout use an `SB1 <rows>` header.
The row count includes a final empty row if the source ends with LF.

Split the bytes at LF to obtain the rows. Within each row, literal backslashes
are doubled, tabs become `\t`, CR becomes `\r`, and each trailing space
becomes `\s`. Other bytes outside printable ASCII become `\xhh` (lowercase
hex). Internal spaces occupy blank cells. After reading, trim unused blank
cells at the right edge, reverse the escapes, and join rows with LF.

### SB2

Pages from larger or wrapped files use an `SB2 <rows> <lf-mask>` header.
Each physical row uses the same byte escapes as SB1. The mask is lowercase
hexadecimal. Bit 0 corresponds to the first printed row, and each set bit
means an original LF follows that row. Recovery concatenates the decoded rows
and inserts LF only where the mask specifies it, including after the final
row when applicable.

### Character reference and checksum

Rows at y=608 and 624 contain the printable ASCII characters 32 through 126
in order, starting a new row after the first 64. These glyphs are the OCR
templates. The row at y=678 contains the lowercase hexadecimal SHA-256 of the
recovered page bytes. A mismatch means the recovery failed.

### SB3 repository books

The grid starts at x=42 with 96 cells, 5.5 points wide and 11 points high.
The header at y=76 is `SB3 <file-id> <part> <parts> <rows> <lf-mask>`.
Source rows begin at y=96. Parts and file IDs start at one, and the mask
uses the same rules as SB2. The calibration page contains the header
`SB3 CALIBRATION` and the printable ASCII character reference at y=96.
Each SHA-256 in the contents covers one complete original file.

### Test checkout and Lulu sandbox

Run the server with these environment variables to show test checkout on ready
repository pages:

- `STRIPE_SECRET_KEY` — a Stripe test-mode API key.
- `STRIPE_WEBHOOK_SECRET` — the signing secret for the test endpoint at
  `/v1/stripe/webhook`. Subscribe to `checkout.session.completed` and
  `checkout.session.async_payment_succeeded`. For local testing, run the Stripe
  CLI listener below and use the signing secret it prints.
- `SOURCEBOUND_PUBLIC_URL` — the app's origin, such as `http://127.0.0.1:8080`.
- `SOURCEBOUND_PRINT_PRICE_CENTS` — the flat USD test price in cents, before tax.
- `SOURCEBOUND_PRINT_TAX_CODE` — set to your confirmed Stripe product tax code to
  enable automatic tax. Stripe lists `txcd_35010000` for bound physical books.
  Set the sandbox head-office address and add a test registration for the
  jurisdiction you want to test in the Stripe Dashboard under **Tax**.
  [Stripe tax codes](https://docs.stripe.com/tax/tax-codes) ·
  [Stripe Tax testing](https://docs.stripe.com/tax/testing)

```sh
stripe listen \
  --events checkout.session.completed,checkout.session.async_payment_succeeded \
  --forward-to http://127.0.0.1:8080/v1/stripe/webhook
```

Checkout collects a US shipping address. Confirmed test payments are recorded
in SQLite's `print_orders` table with the subtotal, tax, and total in cents.
With the Lulu settings below, checkout is available for one ready snapshot.
A signed, paid Stripe test event claims its order in SQLite, then submits one
copy to Lulu sandbox. Lulu receives the SourceBound order ID as its external
ID. A replay for the same order cannot claim it again, even from another
server process using the same SQLite database. Without the Lulu settings,
Stripe checkout still records test payments.

#### Verify a sandbox order locally

1. Build and start the app with the SQLite file you'll use throughout the
   trial. Create a snapshot of a small public repository at
   [the local app](http://127.0.0.1:8080/), wait for it to be ready, and copy
   the ID from its `/repositories/<id>` permalink.

   ```sh
   go build -o sourcebound .
   export SOURCEBOUND_DB="$PWD/sourcebound-sandbox.db"
   ./sourcebound serve
   ```

2. Download the PDF from that snapshot. Host the exact file and a separate
   Lulu cover PDF at direct HTTPS URLs that Lulu can fetch without cookies or
   interactive login. Keep the URLs valid until Lulu finishes processing the
   files. Choose a Lulu POD package that supports the snapshot's US Letter
   (8.5 × 11 in) dimensions and page count. Use that package and page count
   to make a full-wrap cover from Lulu's template. The handoff sends Lulu the
   checksum of the saved snapshot PDF to verify the downloaded interior.
   [Lulu Print API documentation](https://api.lulu.com/docs/)

3. Run the Stripe CLI listener shown above in a separate terminal using the
   same Stripe sandbox as your API key. Stop the app and set the following in
   the app terminal. These prompts read the keys without echoing them in Bash.

   ```bash
   read -rsp 'Stripe test secret key: ' STRIPE_SECRET_KEY; echo
   read -rsp 'Stripe listener signing secret: ' STRIPE_WEBHOOK_SECRET; echo
   read -rsp 'Lulu sandbox client key: ' LULU_CLIENT_KEY; echo
   read -rsp 'Lulu sandbox client secret: ' LULU_CLIENT_SECRET; echo
   export STRIPE_SECRET_KEY STRIPE_WEBHOOK_SECRET LULU_CLIENT_KEY LULU_CLIENT_SECRET
   export SOURCEBOUND_PUBLIC_URL=http://127.0.0.1:8080
   export SOURCEBOUND_PRINT_PRICE_CENTS=2450
   export SOURCEBOUND_LULU_SNAPSHOT_ID='<snapshot ID>'
   export SOURCEBOUND_LULU_INTERIOR_URL='https://<host>/<snapshot>.pdf'
   export SOURCEBOUND_LULU_COVER_URL='https://<host>/<cover>.pdf'
   export SOURCEBOUND_LULU_POD_PACKAGE_ID='<matching Lulu package ID>'
   ./sourcebound serve
   ```

4. Open the saved snapshot, choose **Test print checkout**, and pay with
   Stripe's `4242 4242 4242 4242` test card, a future expiration date, and any
   three-digit CVC. Supply test US shipping, email, and phone details. Copy the
   paid Checkout event ID (`evt_…`) from the listener. In another terminal,
   query the same SQLite file (requires the `sqlite3` CLI).

   ```sh
   sqlite3 -header -column sourcebound-sandbox.db '
     SELECT id, repository_id, stripe_session_id, paid_at, lulu_status, lulu_job_id
     FROM print_orders ORDER BY created_at DESC LIMIT 5;'
   ```

   Find the row for your session. `submitted` with a Lulu job ID means the
   sandbox API accepted the job. In the Lulu sandbox dashboard, open that job
   and confirm its external ID matches the SQLite order ID, its quantity is
   one, and the PDFs finish validation. The handoff creates the Lulu job.
   Any subsequent Lulu sandbox payment is separate.

5. To verify replay locally, open another Bash terminal, enter the same
   listener signing secret, and replace `evt_REPLACE_ME` with the event ID
   from step 4. The Stripe CLI must be logged into the same sandbox. The
   script signs the original event body with a fresh timestamp and forwards
   it to the local webhook.

   ```bash
   read -rsp 'Stripe listener signing secret: ' STRIPE_WEBHOOK_SECRET; echo
   export STRIPE_WEBHOOK_SECRET
   set -o pipefail
   stripe events retrieve evt_REPLACE_ME | python3 -c '
   import hashlib, hmac, os, sys, time, urllib.request
   body = sys.stdin.buffer.read()
   timestamp = str(int(time.time()))
   secret = os.environ["STRIPE_WEBHOOK_SECRET"].encode()
   signature = hmac.new(secret, timestamp.encode() + b"." + body, hashlib.sha256).hexdigest()
   request = urllib.request.Request(
       "http://127.0.0.1:8080/v1/stripe/webhook",
       data=body,
       headers={"Content-Type": "application/json", "Stripe-Signature": f"t={timestamp},v1={signature}"},
   )
   with urllib.request.urlopen(request) as response:
       print(response.status)
   '
   ```

   Expect HTTP 204, the same SQLite job ID, and one Lulu job with that external
   ID. Keep the same database for the original delivery and the replay.

If the order shows `needs_review`, check the app log and search the Lulu
sandbox for the SourceBound order ID. If it stays `submitting` after an
interruption, check Lulu and reconcile the result before placing another
order. An API timeout or lost response can leave Lulu with an accepted job.
SourceBound keeps the claim in either state so that webhook delivery cannot
create a second job.

Run `go test ./...` for automated coverage with mocked Stripe and Lulu HTTP
responses. The tests exercise concurrent and later webhook replays after an
accepted submission and after an ambiguous Lulu error.
