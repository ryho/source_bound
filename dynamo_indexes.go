package main

import (
	"context"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"strings"
	"time"
)

func recordWork(r storedRecord) string {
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
			if r.Address.complete() {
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
func (s *dynamoStore) listIndex(ctx context.Context, attribute, value string) ([]storedRecord, error) {
	records := []storedRecord{}
	var key map[string]types.AttributeValue
	for {
		out, err := s.client.Query(ctx, &dynamodb.QueryInput{TableName: &s.table, IndexName: aws.String("by-" + attribute), KeyConditionExpression: aws.String("#key = :value"), ExpressionAttributeNames: map[string]string{"#key": attribute}, ExpressionAttributeValues: map[string]types.AttributeValue{":value": &types.AttributeValueMemberS{Value: value}}, ExclusiveStartKey: key})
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
func (s *dynamoStore) listRepository(ctx context.Context, repository string) ([]storedRecord, error) {
	return s.listIndex(ctx, "repoKey", strings.ToLower(repository))
}
func (s *dynamoStore) listWork(ctx context.Context, work string) ([]storedRecord, error) {
	return s.listIndex(ctx, "work", work)
}

func (s *dynamoStore) waitLocalIndexes(ctx context.Context) error {
	for {
		table, err := s.client.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: &s.table})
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
