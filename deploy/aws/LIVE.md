# Live Stripe and Lulu deployment

The `sourcebound-live` AWS stack has separate CloudFront, API Gateway, Lambda,
DynamoDB, S3, and failure-queue resources. The existing `sourcebound` stack
continues to use Stripe test mode and Lulu sandbox. The live table has
point-in-time recovery enabled.

## Configure the live providers

1. Read the live stack’s CloudFront URL:

   ```sh
   aws cloudformation describe-stacks --stack-name sourcebound-live --region us-east-1 \
     --query 'Stacks[0].Outputs[?OutputKey==`SiteURL`].OutputValue | [0]' --output text
   ```

2. In the Stripe Dashboard’s **live** environment, create a webhook endpoint at
   the site URL plus `/v1/stripe/webhook`. Select
   `checkout.session.completed` and `checkout.session.async_payment_succeeded`.
   Copy that endpoint’s signing secret. Use a live restricted API key with the
   Checkout Sessions and Tax permissions used by the app. Review your Stripe
   Tax settings and active registrations before accepting real orders.
   [Stripe go-live checklist](https://docs.stripe.com/get-started/checklist/go-live)
3. Get the production client key and secret from the Lulu Developer Portal.
   If you want Lulu to print jobs automatically, configure production billing
   in **Profile → Payments & Billing Data**. Adding a payment method turns on
   automatic payment for submitted jobs. [Lulu automatic payments](https://help.api.lulu.com/en/support/solutions/articles/64000293838-how-do-i-set-up-automatic-payment-fulfillment-for-my-api-orders-)
4. From an interactive terminal at the repository root, run:

   ```sh
   python3 scripts/configure-live.py
   ```

   The prompts hide credentials. The script checks Lulu production
   authentication and stores an encrypted SSM parameter at
   `/sourcebound/live/credentials`. It does not place print jobs or enable
   checkout. Use a separate live admin password of at least 20 characters.

## Deploy the existing live stack

Run one of these from the repository root using the production deploy profile.

```sh
AWS_PROFILE=sourcebound ./deploy.sh production
AWS_PROFILE=sourcebound ./deploy.sh production --static
```

The first command updates the service and publishes the site. The second
publishes only the site. Both check the AWS account, stack and payment mode.
A full deploy enables rollback and publishes even when SAM finds no changes.

After verifying [Lulu status webhooks](SERVERLESS.md#lulu-status-webhooks)
in the sandbox, repeat the registration on the live site under
**Fulfillment orders → Lulu webhook**. Confirm the displayed URL is
the production origin. Sandbox registration does not configure live delivery.

## Change production settings

See the [SAM parameter reference](SERVERLESS.md#sam-parameter-overrides) for all keys, defaults and allowed values.

Edit `parameter_overrides` under `[production.deploy.parameters]` in
`deploy/aws/samconfig.toml`, keeping `PaymentMode=live`. Append space-separated
`Key=value` pairs and run a full production deployment. Omitted parameters
retain their deployed values. Removing an override alone will not revert it.
Keep credentials and private email addresses out of version control. Use a
local uncommitted override for private recipients and remove it after deployment.
Infrastructure changes may require additional permissions beyond routine deploys.

For production, `deploy.sh` packages Lambda code with SAM and submits the
packaged template inline through the AWS CLI. This path requires Python 3.11+
for TOML parsing. The deploy user passes the `SourceBoundLiveCloudFormation`
execution role to CloudFormation. Its permissions cover routine updates to
existing production resources. Review the change set and role permissions
when adding resources or changing their configuration.

- For a domain change, set `PublicURL`, `CustomDomainName` and `CertificateArn` together.
- For admin access, provision the encrypted bundle first, then set
  `LiveSecretsParameter=/sourcebound/live/credentials EnableAdmin=true`.
- Only add `EnablePayments=true` once live billing, credentials and the webhook
  are ready. Verify the webhook and obtain a quote before placing an explicitly
  approved live order. Use staging for test payments.

## Customer order emails

For live checkout, verify `usesourcebound.com` in SES in the deployment region
and obtain production access. Set `OrderEmailFrom=orders@usesourcebound.com`
in the production parameter overrides only after verification. The default is
empty. Sandbox checkout never queues customer mail. Keep link tracking disabled
because order links contain a private token.

Stripe handles receipts. Source Bound queues a confirmation on verified payment
and a shipping notice when Lulu reports SHIPPED. The notification worker uses
the sparse by-mail index and retries expired claims during scheduled refresh.
A crash after SES accepts a message but before the worker records success can
cause a duplicate. The customer email is held separately until the shipping
notice succeeds. Orders paid before activation are excluded.

## Notifications

Set `OrderReviewEmail` for paid orders needing review and `ContactEmail` for
contact form submissions. Confirm each new subscription through the email
from AWS SNS. Check the contact form after confirmation.

Paid orders that enter `needs_review` generate an email with the reason and the admin
orders link. The worker retries failed publishes, and the scheduled refresh
also checks for pending notifications. Emails exclude customer addresses and
payment details. SNS delivery is at least once, so a duplicate is possible.
Orders already in review before this change may need to be updated before they
appear in the review notification index.

The contact form drops submissions with the hidden spam field filled in and
limits accepted submissions to three per source per UTC hour and 30 per site
per UTC day. The recipient address stays in the SNS subscription.
