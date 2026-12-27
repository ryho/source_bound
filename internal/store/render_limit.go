package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

const RendersPerSourceHour = 20

const RendersPerDay = 200

func RateLimitSource(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		remoteAddr = host
	}
	ip, err := netip.ParseAddr(remoteAddr)
	if err != nil {
		return "unknown"
	}
	ip = ip.Unmap().WithZone("")
	if ip.Is6() {
		ip = netip.PrefixFrom(ip, 64).Masked().Addr()
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(ip.String())))
}

func (s *DynamoStore) ReserveRender(ctx context.Context, source string, now time.Time) (time.Duration, error) {
	return s.ReserveRateLimit(ctx, "render-limit", source, now, RendersPerSourceHour, RendersPerDay)
}

func (s *DynamoStore) ReserveRateLimit(ctx context.Context, kind, source string, now time.Time, hourly, daily int) (time.Duration, error) {
	now = now.UTC()
	hour := now.Truncate(time.Hour)
	day := now.Truncate(24 * time.Hour)
	reset := []time.Time{hour.Add(time.Hour), day.Add(24 * time.Hour)}
	counter := func(id string, limit int, expires time.Time) types.TransactWriteItem {
		return types.TransactWriteItem{Update: &types.Update{
			TableName:           &s.Table,
			Key:                 RecordKey(kind, id),
			ConditionExpression: aws.String("attribute_not_exists(accepted) OR accepted < :limit"),
			UpdateExpression:    aws.String("SET expires_at = :expires ADD accepted :one"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":limit":   &types.AttributeValueMemberN{Value: fmt.Sprint(limit)},
				":expires": &types.AttributeValueMemberN{Value: fmt.Sprint(expires.Unix())},
				":one":     &types.AttributeValueMemberN{Value: "1"},
			},
		}}
	}
	_, err := s.Client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			counter(fmt.Sprintf("hour#%d#%s", hour.Unix(), source), hourly, reset[0]),
			counter(fmt.Sprintf("day#%d", day.Unix()), daily, reset[1]),
		},
	})
	var canceled *types.TransactionCanceledException
	if errors.As(err, &canceled) {
		for i := min(len(reset), len(canceled.CancellationReasons)) - 1; i >= 0; i-- {
			if aws.ToString(canceled.CancellationReasons[i].Code) == "ConditionalCheckFailed" {
				return reset[i].Sub(now), nil
			}
		}
	}
	return 0, err
}
