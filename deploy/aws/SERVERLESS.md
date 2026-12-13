# Deployment for low traffic

`serverless.yml` runs the API and background jobs on demand. It creates no ECS
service, load balancer, RDS database, NAT gateway, or provisioned Lambda capacity.

Requests go through CloudFront to static files in private S3 or through API
Gateway to the Go Lambda API. DynamoDB Streams triggers a separate Lambda when
a snapshot is queued or a paid order is ready for fulfillment. A scheduled
Lambda checks active Lulu orders every 30 minutes. No permanent worker polls
the database in this deployment.

The renderer currently has a 60-second processing limit. The worker has 2 GB of
memory, a 120-second invocation timeout and at most two concurrent executions.
Larger workloads can later use Fargate tasks without changing the API. A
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
payment credentials blank and PublicURL at its placeholder. This creates
billable resources. Review the SAM changeset before executing it.

Read SiteURL and WebsiteBucket from the stack outputs. Upload the frontend:

```sh
aws s3 sync site/ s3://YOUR-WEBSITE-BUCKET/ --cache-control 'public,max-age=300'
```

Update the stack's PublicURL parameter to its SiteURL. Use the same URL for the
site and API via CloudFront so checkout and admin actions retain their existing
origin checks. `GO_API_HOST` supplies the known public host to the Lambda adapter.
The static frontend uses its own origin by default; no config.js edit is needed.

Enable sandbox payments in a subsequent update with StripeSecretKey,
StripeWebhookSecret, LuluClientKey and LuluClientSecret. Parameters are NoEcho.
Prefer CloudFormation Secrets Manager dynamic references over literal secret
values, and avoid saving literal credentials in samconfig.toml or shell history.
Configure the Stripe webhook endpoint at SiteURL + `/v1/stripe/webhook`.
The app still requires Stripe test keys and uses Lulu's sandbox endpoints.

Set AdminPassword (at least 20 characters) to enable admin routes. The static
pages are index.html, repository.html, snapshot.html and order.html. Existing
server-rendered repository, order, and protected admin routes remain available
through Lambda as compatibility paths. Stripe currently returns to that order
route. No custom domain is needed initially; use the supplied CloudFront domain.

For frontend updates, upload the files and invalidate affected CloudFront paths,
or wait for their cache entries to expire. Build and deploy the Lambda package
again for backend updates.

## Costs and operating limits

The baseline is stored data and assets, plus the small scheduled order check.
There is no always-running application compute. Request volume, storage, PDF
downloads and rendering duration determine the variable bill. Add an AWS Budget
alert in the account before a public launch. It reports spending and does not
place a hard ceiling on charges.

API Gateway throttles at 10 requests/second with a burst of 20. Worker concurrency
is capped at two. These are initial controls for a hobby deployment; adjust them
after measuring actual usage. Duplicate stream deliveries are expected, and job
claims/payment state use conditional writes. Interrupted Lulu submissions are
held for review to prevent an automatic duplicate order.

Public PDF downloads receive 15-minute signed S3 redirects after the license
gate. Lulu receives its own longer-lived S3 URLs. The Go API does not transfer
the public PDF body on AWS. API Gateway/Lambda request payload limits still apply
to the old scan-upload endpoint; large scans should use the local CLI until a
direct-upload workflow is added.

This template creates a fresh DynamoDB table with by-kind, by-repoKey and by-work
indexes. Do not repoint it at an older table without adding and backfilling those
indexes. DynamoDB Local creates/backfills them automatically when needed.

Before going public, verify API Gateway, CloudFront, stream delivery, alarms,
Stripe webhooks and Lulu PDF fetching in the deployed AWS account. Local tests
exercise the Go handlers and simulated Lambda events, not AWS's managed routing
or stream event source mapping. No deployment has been performed by these edits.
