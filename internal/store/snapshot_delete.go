package store

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

func (s *DynamoStore) SnapshotOrders(ctx context.Context, id string) (quotes []string, hasOrders bool, err error) {
	expirationCutoff := time.Now().Add(-time.Hour).Unix()
	pages := dynamodb.NewScanPaginator(s.Client, &dynamodb.ScanInput{
		TableName: &s.Table, ConsistentRead: aws.Bool(true), ProjectionExpression: aws.String("#data"),
		FilterExpression:          aws.String("#kind = :order"),
		ExpressionAttributeNames:  map[string]string{"#data": "data", "#kind": "kind"},
		ExpressionAttributeValues: map[string]types.AttributeValue{":order": &types.AttributeValueMemberS{Value: "order"}},
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return nil, false, err
		}
		for _, item := range page.Items {
			order, err := decodeRecord(item)
			if err != nil {
				return nil, false, err
			}
			if order.Snapshot != id {
				continue
			}
			if order.Paid != 0 || order.LuluID != 0 {
				return nil, true, nil
			}
			if order.QuoteExpires == 0 || order.SessionExpires != 0 || order.Session != "" {
				if !order.checkoutExpiredBy(expirationCutoff) {
					return nil, true, nil
				}
				continue
			}
			quotes = append(quotes, order.ID)
		}
	}
	return quotes, false, nil
}

func (s *DynamoStore) Delete(ctx context.Context, kind, id string) error {
	_, err := s.Client.DeleteItem(ctx, &dynamodb.DeleteItemInput{TableName: &s.Table, Key: RecordKey(kind, id)})
	return err
}

func (order StoredRecord) checkoutExpiredBy(cutoff int64) bool {
	return order.SessionExpires > 0 && order.SessionExpires <= cutoff
}
