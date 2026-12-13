These fixtures exercise the removed SQLite/PostgreSQL implementation. They are
retained as a reference for converting additional scenarios to DynamoDB tests.
They are outside the active Go test suite. DynamoDB concurrency, payment,
artifact publication and interrupted fulfillment are covered by
`dynamo_store_test.go` against DynamoDB Local.
