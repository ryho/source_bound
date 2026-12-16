# Deployment for low traffic

`serverless.yml` runs the API and background jobs on demand. It creates no ECS
service, load balancer, RDS database, NAT gateway, or provisioned Lambda capacity.

Requests go through CloudFront to static files in private S3 or through API
Gateway to the Go Lambda API. DynamoDB Streams triggers separate Lambda consumers for PDF rendering and
paid-order fulfillment. Each consumer has its own checkpoint and retry limit. A scheduled
Lambda checks active Lulu orders every 30 minutes. No permanent worker polls
the database in this deployment.

The renderer currently has a 60-second processing limit. The worker has 2 GB of
memory and a 120-second invocation timeout. Concurrency reservations default to
omitted so accounts with small Lambda quotas can deploy. WorkerConcurrency=0 and
RefreshConcurrency=0 mean omit the reservation property; they never set a Lambda
function's reserved concurrency to zero, which would disable invocations.
After the regional quota permits it, WorkerConcurrency=2 and RefreshConcurrency=1
restore the intended per-function caps. Without reservations, functions share
the account's unreserved concurrency; there is no two-worker global cap.
A
CloudWatch alarm flags worker events sent to the failure queue. Inspect that
queue and the worker logs if a job stays queued or running. After fixing a
failure, requeue the snapshot through a new print run; reconcile ambiguous
Lulu submissions through the protected admin page before taking further action.

## Prepare locally

Install AWS CLI and AWS SAM CLI, and authenticate to the intended AWS account.
These tools are required for deployment; the application needs neither for local
development. Run all commands below from the repository root.

```sh
sh scripts/build-lambda.sh
sam validate --lint --template-file deploy/aws/serverless.yml
sam deploy --template-file deploy/aws/serverless.yml --guided --resolve-s3 --capabilities CAPABILITY_IAM
```

The build produces `.build/lambda/bootstrap`, a Linux ARM64 executable. Docker
and ECR are not required for this deployment. The first deployment can leave
EnablePayments=false, EnableAdmin=false and PublicURL at its placeholder. Secret
parameters default to the literal `disabled`, which SAM can accept without an
empty-value prompt loop. When a feature is disabled, its credential parameters
are ignored and its Lambda environment variables are explicitly empty. Existing
placeholder parameter values are also ignored while these switches are false.
This creates
billable resources. Review the SAM changeset before executing it.

Read SiteURL and WebsiteBucket from the stack outputs. Upload the frontend:

```sh
aws s3 sync site/ s3://YOUR-WEBSITE-BUCKET/ --cache-control 'public,max-age=300'
```

Update the stack's PublicURL parameter to its SiteURL. Use the same URL for the
site and API via CloudFront so checkout and admin actions retain their existing
origin checks. `GO_API_HOST` supplies the known public host to the Lambda adapter.
The static frontend uses its own origin by default; no config.js edit is needed.

Enable sandbox payments in a subsequent update with EnablePayments=true and StripeSecretKey,
StripeWebhookSecret, LuluClientKey and LuluClientSecret. Parameters are NoEcho.
Prefer CloudFormation Secrets Manager dynamic references over literal secret
values, and avoid saving literal credentials in samconfig.toml or shell history.
Configure the Stripe webhook endpoint at SiteURL + `/v1/stripe/webhook`.
The app still requires Stripe test keys and uses Lulu's sandbox endpoints.

Set EnableAdmin=true and AdminPassword (at least 20 characters) to enable admin routes. The website serves static pages for repository history, snapshots, checkout, and order status.
Stripe returns buyers to the static order page. No custom domain is needed initially.

For frontend updates, upload the files and invalidate affected CloudFront paths,
or wait for their cache entries to expire. Build and deploy the Lambda package
again for backend updates.

## Sandbox credential bundle

Prefer `SandboxSecretsParameter=/sourcebound/sandbox/credentials` to literal
credential parameters. This is an existing SSM **Standard SecureString**, with
JSON string fields `STRIPE_SECRET_KEY`, `STRIPE_WEBHOOK_SECRET`, `LULU_CLIENT_KEY`,
`LULU_CLIENT_SECRET`, and `SOURCEBOUND_ADMIN_PASSWORD`. The application retrieves
it once at cold start and retains values in memory. Only its path is configured
in Lambda; each function may read only that exact parameter. The default AWS
SSM encryption key is used. Standard Parameter Store avoids a monthly secret
storage charge. Rotate values in SSM and redeploy/recycle functions to reload.

`scripts/configure-sandbox.py` validates the local sandbox keys, registers the
deployed Stripe endpoint, and writes the encrypted bundle without printing
secrets. It preserves the local Stripe CLI listener's separate signing secret.
Enable `EnablePayments=true` and `EnableAdmin=true` after provisioning the bundle.
The generated admin password can be retrieved privately from Parameter Store;
the HTTP Basic username is `admin`. Keep this parameter outside source control
and never save its decrypted output into `samconfig.toml`.

```sh
python3 scripts/configure-sandbox.py --origin https://YOUR-CLOUDFRONT-DOMAIN --stripe-account YOUR_SANDBOX_ACCOUNT
```

Sandbox Tax settings and registrations are independent of live mode. Configure
the sandbox's Tax settings before checkout. Automatic tax only collects where
an active registration exists. Payments remain test-only and Lulu requests use
its sandbox host. Test the deployed webhook and resulting print job before
considering the integration verified.

The shipping quote requests Lulu's available services and selects the least
expensive USD service for a residential destination. This includes orders too
heavy for MAIL. The selected level and shipping amount are saved on the order;
fulfillment uses that same level. The Lambda adapter splits comma-separated
headers into multiple values, so Stripe's signature header is reassembled
before validating the original request body.

## Costs and operating limits

The baseline is stored data and assets, plus the small scheduled order check.
There is no always-running application compute. Request volume, storage, PDF
downloads and rendering duration determine the variable bill. Add an AWS Budget
alert in the account before a public launch. It reports spending and does not
place a hard ceiling on charges.

API Gateway throttles at 10 requests/second with a burst of 20. PDF submissions
also use atomic DynamoDB counters: 20 per source address per UTC hour and
200 per UTC day across the site. IPv6 addresses are grouped by /64. Rejected
admissions return HTTP 429 with a Retry-After header. Valid submissions consume
quota before GitHub lookup and rendering. DynamoDB TTL removes expired counters.
Optional worker and refresh reservations can be enabled after checking the
regional quota.

Set `WorkerFailureEmail` to subscribe an inbox to the worker failure queue alarm.
The recipient must confirm the subscription through the AWS SNS email. The topic receives a direct alert when a snapshot records a failed
render. It also receives an alarm notification when the failure queue becomes
nonempty after a stream event exhausts its retries.
These are initial controls for a hobby deployment; adjust them
after measuring actual usage. Duplicate stream deliveries are expected, and job
claims/payment state use conditional writes. Interrupted Lulu submissions are
held for review to prevent an automatic duplicate order.

Public PDF downloads receive 15-minute signed S3 redirects after the license
gate. Lulu receives its own longer-lived S3 URLs. The Go API does not transfer
the public PDF body on AWS. API Gateway/Lambda request payload limits still apply
to scan uploads; large scans should use the local CLI until a
direct-upload workflow is added.

This template creates a fresh DynamoDB table with by-kind, by-repoKey and by-work
indexes. DynamoDB Local creates those indexes automatically.

Before going public, verify API Gateway, CloudFront, stream delivery, alarms,
Stripe webhooks and Lulu PDF fetching in the deployed AWS account. Local tests
exercise the Go handlers and simulated Lambda events, not AWS's managed routing
or stream event source mapping.
