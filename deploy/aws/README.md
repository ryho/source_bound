# AWS sandbox staging

SourceBound runs the same Go HTTP server and background worker on your laptop
or in ECS. The staging stack keeps PDFs in a private S3 bucket and jobs and
orders in a private RDS PostgreSQL instance. Stripe and Lulu remain in sandbox
mode. The stack creates billable AWS resources.

## Local without AWS

```sh
go run . serve
```

With no `SOURCEBOUND_DATABASE_URL` or `PGHOST`, the app uses SQLite.
`SOURCEBOUND_DB` selects its file. With no `SOURCEBOUND_S3_BUCKET`, PDFs stay in
the database. Local renders and downloads require no AWS credentials. To run
the image locally, mount a container-writable volume at `/data` and map port
8080.

## Prepare a staging deployment

1. Choose a VPC with two public subnets and an internet gateway, and two private
   database subnets across two Availability Zones. Obtain an ACM certificate
   in the same AWS region for a staging hostname you control. The load
   balancer serves public HTTPS. The tasks use public IPs for outbound calls
   and receive inbound traffic on port 8080 only from the load balancer.
2. Build the image for Linux x86-64 and push it to your ECR repository.
   Supply the image URI with its tag or digest to the stack.

   ```sh
   docker buildx build --platform linux/amd64 --tag "$IMAGE_URI" --push .
   ```

3. Optionally create a Secrets Manager JSON secret containing
   `STRIPE_SECRET_KEY`, `STRIPE_WEBHOOK_SECRET`, `LULU_CLIENT_KEY`, and
   `LULU_CLIENT_SECRET`. Use the Stripe **sandbox endpoint** signing secret
   for `https://<staging-hostname>/v1/stripe/webhook`. The local Stripe CLI
   listener's secret is separate. Subscribe to `checkout.session.completed`
   and `checkout.session.async_payment_succeeded`. If you want to deploy
   before configuring sandbox checkout, omit the secret and update the stack
   once these four values are available. Supply the secret ARN only.
4. Deploy the stack with the VPC, subnets, ACM ARN, image URI, and hostname.
   A comma-separated subnet list is accepted for each subnet parameter.

   ```sh
   aws cloudformation deploy \
     --stack-name sourcebound-staging \
     --template-file deploy/aws/staging.yml \
     --capabilities CAPABILITY_IAM \
     --parameter-overrides \
       VpcId="$VPC_ID" PublicSubnets="$PUBLIC_SUBNETS" \
       DatabaseSubnets="$DB_SUBNETS" ImageUri="$IMAGE_URI" \
       Hostname="$STAGING_HOSTNAME" CertificateArn="$CERTIFICATE_ARN"
   ```

   Add `SandboxSecretArn="$SANDBOX_SECRET_ARN"` to enable checkout. To enable
   `/admin/orders`, add `AdminSecretArn="$ADMIN_SECRET_ARN"`. Store a strong
   password of at least 20 characters as the raw secret value and sign in
   as `admin`. Point the staging hostname at the load balancer using the stack outputs. The
   `/healthz` endpoint checks database connectivity; the stack expects HTTP 204.

## Verify staging

Staging enforces snapshot license review. A clean Unlicense or 0BSD snapshot
with its generated notices appendix is approved automatically. For snapshots
eligible for manual review, open `/admin/licenses` and inspect the pinned
commit and production interiors before approving the exact edition.
Run `python3 scripts/smoke.py "https://$STAGING_HOSTNAME" --snapshot "$SNAPSHOT_ID"`
with `pdfinfo` installed to verify history and downloads for that reviewed
snapshot. Add `--checkout` with the Stripe sandbox API key loaded to exercise an unpaid
checkout quote and volume selection. For a fulfillment test, create a new
Stripe test checkout, confirm the same address used for the quote, complete
it with a test card, and verify that Lulu can fetch both signed S3 URLs and
accept the files. Replay the same Stripe event and verify there is still one
Lulu job. The signed URL is valid for up to six hours, bounded by the task
credentials used to sign it. Inspect Lulu processing failures promptly.

The app initializes an empty Postgres database. Existing SQLite databases
continue to work locally. This deployment does not import local snapshots or
orders. Snapshot PDFs are published in SQL only after all their S3 uploads
succeed. If a worker is interrupted, unreferenced objects under its attempt
prefix may remain; leave active prefixes intact when cleaning up old attempts.
CloudFormation retains the S3 bucket and takes a final database snapshot
when you delete the stack.

Staging uses the RDS-managed database credential. Before making a paid
production launch, provision a restricted database role, configure production
checkout explicitly, and add access controls and quotas for repository
submissions.

[AWS ECS task roles](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/task-iam-roles.html) ·
[S3 presigned URL lifetime](https://docs.aws.amazon.com/AmazonS3/latest/userguide/using-presigned-url.html)
