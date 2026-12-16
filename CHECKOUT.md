# Printing and checkout

The static `site/checkout.html` page lets buyers select any volumes and 1–10
copies of each in the first box. It offers paperback or casewrap hardcover,
with matte or gloss covers. All interiors are standard black-and-white on
60# white paper, US Letter. All covers remain in color.

Paperback covers use the saved PDF. Hardcover covers are prepared from its
front/back panels without rasterizing the artwork or text. Lulu's dimensions
API supplies the exact cover size for each volume's page count and selected
SKU; the panels are repositioned inside the casewrap margins. The original
paperback spine is discarded. This also works for existing saved print runs,
without regenerating their interior PDFs. A separate hardcover artifact is
saved and used in fulfillment. Older paid orders retain their saved print SKU.

“See book prices” works before entering an address. It calls Lulu using a
representative US destination and displays estimated books-only prices,
excluding delivery and customer sales tax. It creates no order and no Stripe
session. The final address-specific quote can differ due to supplier location,
taxes, handling charges, and the processing reserve on delivery.

Lulu supplies the current costs for the selected books, quantities, and address.
Pricing includes the complete supplier total, including supplier taxes and fees,
then adds a configurable margin per physical book and processing reserve.
The default margin is $5/book. The reserve defaults to 2.9% plus $0.30/order.
These are pricing assumptions, not a guarantee of every payment method's fees.
Books and delivery are itemized; Stripe Tax estimates customer tax before the
redirect and confirms it in Checkout. No extra supplier charges are collected
after payment.

Configure `SOURCEBOUND_PRINT_MARGIN_CENTS` and `SOURCEBOUND_PAYMENT_RESERVE_BPS`
locally; on AWS use SAM parameters `PrintMarginCents` and `PaymentReserveBPS`.
Review these settings against actual vendor costs and payment fees before live
payments. Local development and the sandbox stack use Stripe test keys and
Lulu sandbox. The separate [live stack](deploy/aws/LIVE.md) uses live Stripe
keys and Lulu production credentials.

Quotes last 15 minutes. A quote that never starts checkout becomes eligible for DynamoDB cleanup 24 hours after it expires. Starting checkout removes that cleanup deadline. The backend saves selected volumes, SKU, quantity,
unit prices, delivery level, cost, and a hash of the quoted destination on the
order. The review page submits only its unguessable quote ID. Checkout ignores
client-supplied amounts/options, rechecks the snapshot's license permission,
and reuses a persisted Stripe session on retry. Stripe sessions expire after
31 minutes. Signed paid webhooks verify the saved subtotal and delivery charge;
address changes that invalidate the quote are held for review.

Fulfillment uses the exact saved SKU, quantity, and delivery service. The tests
exercise quote → saved order → Stripe request → signed webhook → Lulu request,
including replay, expired quote, and attempted client-side price/option changes.
To run the DynamoDB integration tests against a local test instance:

```sh
SOURCEBOUND_TEST_DYNAMODB_ENDPOINT=http://127.0.0.1:8000 go test -tags lambda.norpc -run 'TestDynamoPrintQuote|TestDynamoCheckout' .
```
