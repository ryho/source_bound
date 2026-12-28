package store

import (
	"context"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// Mail is independent of the fulfillment work index. A failed delivery must
// never prevent an order from being printed or polled.
func (r StoredRecord) PendingEmail() string {
	if r.Kind == "snapshot" {
		if r.Status != "ready" || len(r.PrintPages) == 0 || len(r.ApprovalEmails) == 0 || !r.License.Distributable(r.Reviewed, r.ReviewBasis, r.ReviewAtCostOnly, r.AtCost) {
			return ""
		}
		for _, until := range r.ApprovalEmails {
			if until == 0 {
				return "pending"
			}
		}
		return "claimed"
	}
	if r.Kind != "order" || r.Paid == 0 || r.CustomerEmail == "" || (r.ConfirmationSentAt != 0 && (r.VendorStatus != "SHIPPED" || r.ShippingSentAt != 0)) {
		return ""
	}
	if r.EmailClaimUntil != 0 {
		return "claimed"
	}
	return "pending"
}

func (s *DynamoStore) ListPendingEmails(ctx context.Context, state string) ([]StoredRecord, error) {
	return s.listIndex(ctx, "mail", state)
}

func RecordWork(r StoredRecord) string {
	if r.Kind == "snapshot" {
		if r.Status == "queued" {
			return "render"
		}
		if r.Status == "running" {
			return "running"
		}
		if r.Status == "failed" && r.FailureNotifiedAt == 0 {
			return "render-failed"
		}
	}
	if r.Kind == "order" && r.Paid > 0 {
		switch r.LuluStatus {
		case "awaiting_payment":
			if r.Address.Complete() {
				return "fulfill"
			}
		case "submitting":
			return "submitting"
		case "needs_review":
			if r.ReviewNotifiedAt == 0 {
				return "review"
			}
		case "submitted":
			if r.VendorStatus != "SHIPPED" && r.VendorStatus != "CANCELED" && r.VendorStatus != "REJECTED" {
				return "poll"
			}
		}
	}
	return ""
}

func (s *DynamoStore) listIndex(ctx context.Context, attribute, value string) ([]StoredRecord, error) {
	records := []StoredRecord{}
	var key map[string]types.AttributeValue
	for {
		out, err := s.Client.Query(ctx, &dynamodb.QueryInput{TableName: &s.Table, IndexName: aws.String("by-" + attribute), KeyConditionExpression: aws.String("#key = :value"), ExpressionAttributeNames: map[string]string{"#key": attribute}, ExpressionAttributeValues: map[string]types.AttributeValue{":value": &types.AttributeValueMemberS{Value: value}}, ExclusiveStartKey: key})
		if err != nil {
			return nil, err
		}
		for _, item := range out.Items {
			r, err := decodeRecord(item)
			if err != nil {
				return nil, err
			}
			records = append(records, r)
		}
		key = out.LastEvaluatedKey
		if len(key) == 0 {
			break
		}
	}
	return records, nil
}

func (s *DynamoStore) ListRepository(ctx context.Context, repository string) ([]StoredRecord, error) {
	return s.listIndex(ctx, "repoKey", strings.ToLower(repository))
}

func (s *DynamoStore) ListWork(ctx context.Context, work string) ([]StoredRecord, error) {
	return s.listIndex(ctx, "work", work)
}

func (s *DynamoStore) waitLocalIndexes(ctx context.Context) error {
	for {
		table, err := s.Client.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: &s.Table})
		if err != nil {
			return err
		}
		ready := true
		for _, index := range table.Table.GlobalSecondaryIndexes {
			if index.IndexStatus != types.IndexStatusActive {
				ready = false
			}
		}
		if ready {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}
