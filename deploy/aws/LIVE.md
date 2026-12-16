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

## Order review emails

Set the recipient and deploy the notification configuration:

```sh
ORDER_REVIEW_EMAIL=you@example.com ./deploy_live.sh configure-review
```

Confirm the AWS SNS subscription using the email sent by AWS. Paid orders
that enter `needs_review` generate an email with the reason and the admin
orders link. The worker retries failed publishes, and the scheduled refresh
also checks for pending notifications. Emails exclude customer addresses and
payment details. SNS delivery is at least once, so a duplicate is possible.
Orders already in review before this change may need to be updated before they
appear in the review notification index.

## Publish or enable checkout

Use `./deploy_live.sh publish` to publish static files to the live website
bucket. For backend code changes that do not alter stack settings, use
`./deploy_live.sh deploy-service`; it builds and deploys the Lambda while
preserving the live stack's current parameters, then publishes the site. When
the production credentials, billing, and webhook are ready,
`./deploy_live.sh enable-payments` enables live checkout and admin access.
It builds and deploys the backend, publishes the site, and invalidates
CloudFront. Use the sandbox stack for test payments.

After activation, verify the live webhook configuration and obtain a price
quote before placing an explicitly approved live order. The sandbox smoke test
uses a Stripe test key and is intended for the sandbox stack.


## Contact inbox

Configure delivery to your private inbox:

```sh
CONTACT_EMAIL=you@example.com ./deploy_live.sh configure-contact
```

Confirm the AWS SNS subscription in your inbox and run
`./deploy_live.sh publish`. Send a message from the site to verify delivery.
The form collects a reply email, a message, and an
optional order reference. The recipient address is kept in the SNS subscription.
The API drops submissions with the hidden spam field filled in and limits
accepted submissions to three per source per UTC hour and 30 per UTC day across
the site. Reply from an alias if you want your personal address to stay private.
