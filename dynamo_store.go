package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var errNotFound = errors.New("record not found")
var errConflict = errors.New("record changed concurrently")

const unusedQuoteRetention = 24 * time.Hour

type optionalTimestamp struct {
	Int64 int64
	Valid bool
}

// Each snapshot and order is an independently versioned aggregate. Payment and
// fulfillment state share one order item, so their transitions are atomic.
type storedRecord struct {
	FeaturedIDs                                             []string                `json:"featured_ids,omitempty"`
	FeaturedItemCopy                                        map[string]featuredCopy `json:"featured_item_copy,omitempty"`
	ID, Kind, Repository, Snapshot, Status, Message         string
	Branch, SHA, CommitDate                                 string
	Created, Finished, Lease, Attempt                       int64
	SourceFiles, SkippedFiles                               int
	Options                                                 editionOptions
	Omitted                                                 []string
	PrintPages                                              []int
	Prefix                                                  string
	RebuildBackup                                           string
	License                                                 licenseAssessment
	Reviewed, AtCost, ReviewAtCostOnly                      bool
	ReviewBasis                                             string
	ReviewedAt                                              int64
	Volumes                                                 []int
	Amount, Shipping, Tax, Total, Cost                      int64
	Destination, Session, LuluStatus, Package, VendorStatus string
	ShippingLevel                                           string
	ShippingName                                            string
	ShippingChoices                                         []quotedShipping
	ReviewReason                                            string
	FailureNotifiedAt                                       int64
	ReviewNotifiedAt                                        int64
	ReviewClaimUntil                                        int64
	Copies                                                  int
	UnitAmounts                                             []int64
	PrintOption, CheckoutURL                                string
	QuoteTokenHash, OrderViewToken                          string
	QuoteExpires, SessionExpires                            int64
	Paid, LuluID, RefreshAt, ClaimUntil                     int64
	LuluPaidCents                                           int64
	Address                                                 luluAddress
	Version                                                 int64 `json:"-"`
}
type dynamoStore struct {
	client *dynamodb.Client
	table  string
}

func openDynamo(ctx context.Context) (*dynamoStore, error) {
	endpoint := os.Getenv("SOURCEBOUND_DYNAMODB_ENDPOINT")
	opts := []func(*config.LoadOptions) error{}
	if endpoint != "" {
		if !strings.HasPrefix(endpoint, "http://127.0.0.1:") && !strings.HasPrefix(endpoint, "http://localhost:") {
			return nil, errors.New("local DynamoDB endpoint must use localhost or 127.0.0.1")
		}
		opts = append(opts, config.WithRegion("us-east-1"), config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("local", "local", "")))
	}
	cfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, err
	}
	table := os.Getenv("SOURCEBOUND_DYNAMODB_TABLE")
	if table == "" {
		table = "sourcebound"
	}
	client := dynamodb.NewFromConfig(cfg, func(o *dynamodb.Options) {
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
		}
	})
	s := &dynamoStore{client: client, table: table}
	if endpoint != "" {
		definitions := []types.AttributeDefinition{
			{AttributeName: aws.String("pk"), AttributeType: types.ScalarAttributeTypeS},
			{AttributeName: aws.String("created"), AttributeType: types.ScalarAttributeTypeN},
		}
		var indexes []types.GlobalSecondaryIndex
		for _, attribute := range []string{"kind", "repoKey", "work"} {
			definitions = append(definitions, types.AttributeDefinition{AttributeName: aws.String(attribute), AttributeType: types.ScalarAttributeTypeS})
			indexes = append(indexes, types.GlobalSecondaryIndex{
				IndexName: aws.String("by-" + attribute),
				KeySchema: []types.KeySchemaElement{
					{AttributeName: aws.String(attribute), KeyType: types.KeyTypeHash},
					{AttributeName: aws.String("created"), KeyType: types.KeyTypeRange},
				},
				Projection: &types.Projection{ProjectionType: types.ProjectionTypeAll},
			})
		}
		_, err = client.CreateTable(ctx, &dynamodb.CreateTableInput{
			TableName: &table, BillingMode: types.BillingModePayPerRequest,
			AttributeDefinitions: definitions, GlobalSecondaryIndexes: indexes,
			KeySchema: []types.KeySchemaElement{{AttributeName: aws.String("pk"), KeyType: types.KeyTypeHash}},
		})
		var exists *types.ResourceInUseException
		if err != nil && !errors.As(err, &exists) {
			return nil, err
		}
		if err = dynamodb.NewTableExistsWaiter(client).Wait(ctx, &dynamodb.DescribeTableInput{TableName: &table}, 20*time.Second); err != nil {
			return nil, err
		}
		if err = s.waitLocalIndexes(ctx); err != nil {
			return nil, err
		}
	}
	return s, nil
}
func recordKey(kind, id string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: kind + "#" + id}}
}
func decodeRecord(item map[string]types.AttributeValue) (storedRecord, error) {
	var r storedRecord
	if len(item) == 0 {
		return r, errNotFound
	}
	data, ok := item["data"].(*types.AttributeValueMemberS)
	if !ok {
		return r, errors.New("invalid DynamoDB record")
	}
	err := json.Unmarshal([]byte(data.Value), &r)
	if v, ok := item["version"].(*types.AttributeValueMemberN); ok {
		_, _ = fmt.Sscan(v.Value, &r.Version)
	}
	return r, err
}
func (s *dynamoStore) get(ctx context.Context, kind, id string) (storedRecord, error) {
	out, err := s.client.GetItem(ctx, &dynamodb.GetItemInput{TableName: &s.table, Key: recordKey(kind, id), ConsistentRead: aws.Bool(true)})
	if err != nil {
		return storedRecord{}, err
	}
	return decodeRecord(out.Item)
}
func (s *dynamoStore) put(ctx context.Context, r *storedRecord) error {
	return s.putRecord(ctx, r, nil)
}

func (s *dynamoStore) putOrder(ctx context.Context, order *storedRecord) error {
	snapshot, err := s.get(ctx, "snapshot", order.Snapshot)
	if err != nil {
		return err
	}
	if snapshot.Status != "ready" {
		return errConflict
	}
	return s.putRecord(ctx, order, &snapshot)
}

func (s *dynamoStore) putRecord(ctx context.Context, r *storedRecord, snapshot *storedRecord) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(data) > 350000 {
		return errors.New("snapshot metadata exceeds DynamoDB item budget")
	}
	item := recordKey(r.Kind, r.ID)
	item["kind"] = &types.AttributeValueMemberS{Value: r.Kind}
	item["created"] = &types.AttributeValueMemberN{Value: fmt.Sprint(r.Created)}
	item["data"] = &types.AttributeValueMemberS{Value: string(data)}
	item["version"] = &types.AttributeValueMemberN{Value: fmt.Sprint(r.Version + 1)}
	if r.Kind == "order" && r.QuoteExpires > 0 && r.SessionExpires == 0 && r.Session == "" && r.Paid == 0 {
		expiration := time.Unix(r.QuoteExpires, 0).Add(unusedQuoteRetention).Unix()
		item["expires_at"] = &types.AttributeValueMemberN{Value: fmt.Sprint(expiration)}
	}
	if r.Kind == "snapshot" {
		item["repoKey"] = &types.AttributeValueMemberS{Value: strings.ToLower(r.Repository)}
	}
	if work := recordWork(*r); work != "" {
		item["work"] = &types.AttributeValueMemberS{Value: work}
	}
	input := &dynamodb.PutItemInput{TableName: &s.table, Item: item, ConditionExpression: aws.String("attribute_not_exists(pk)")}
	if r.Version > 0 {
		input.ConditionExpression = aws.String("version = :v")
		input.ExpressionAttributeValues = map[string]types.AttributeValue{":v": &types.AttributeValueMemberN{Value: fmt.Sprint(r.Version)}}
	}
	if snapshot == nil {
		_, err = s.client.PutItem(ctx, input)
	} else {
		_, err = s.client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
			TransactItems: []types.TransactWriteItem{
				{ConditionCheck: &types.ConditionCheck{
					TableName: &s.table, Key: recordKey("snapshot", snapshot.ID),
					ConditionExpression:       aws.String("version = :v"),
					ExpressionAttributeValues: map[string]types.AttributeValue{":v": &types.AttributeValueMemberN{Value: fmt.Sprint(snapshot.Version)}},
				}},
				{Put: &types.Put{TableName: &s.table, Item: item, ConditionExpression: input.ConditionExpression, ExpressionAttributeValues: input.ExpressionAttributeValues}},
			},
		})
		var canceled *types.TransactionCanceledException
		if errors.As(err, &canceled) {
			for _, reason := range canceled.CancellationReasons {
				if code := aws.ToString(reason.Code); code == "ConditionalCheckFailed" || code == "TransactionConflict" {
					return errConflict
				}
			}
		}
	}
	var conflict *types.ConditionalCheckFailedException
	if errors.As(err, &conflict) {
		return errConflict
	}
	if err == nil {
		r.Version++
	}
	return err
}
func (s *dynamoStore) update(ctx context.Context, kind, id string, change func(*storedRecord) error) error {
	for i := 0; i < 12; i++ {
		r, err := s.get(ctx, kind, id)
		if err != nil {
			return err
		}
		if err = change(&r); err != nil {
			return err
		}
		err = s.put(ctx, &r)
		if !errors.Is(err, errConflict) {
			return err
		}
	}
	return errConflict
}
func (s *dynamoStore) list(ctx context.Context, kind string) ([]storedRecord, error) {
	var records []storedRecord
	var key map[string]types.AttributeValue
	for {
		out, err := s.client.Query(ctx, &dynamodb.QueryInput{TableName: &s.table, IndexName: aws.String("by-kind"), KeyConditionExpression: aws.String("kind = :k"), ExpressionAttributeValues: map[string]types.AttributeValue{":k": &types.AttributeValueMemberS{Value: kind}}, ExclusiveStartKey: key})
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
	sort.Slice(records, func(i, j int) bool {
		if records[i].Created == records[j].Created {
			return records[i].ID < records[j].ID
		}
		return records[i].Created < records[j].Created
	})
	return records, nil
}
func (s *dynamoStore) ping(ctx context.Context) error {
	_, err := s.client.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: &s.table})
	return err
}

type localArtifacts struct{ dir string }

func (s *localArtifacts) path(key string) (string, error) {
	if filepath.IsAbs(key) || strings.Contains(key, "..") {
		return "", errors.New("invalid artifact key")
	}
	return filepath.Join(s.dir, filepath.FromSlash(key)), nil
}
func (s *localArtifacts) put(ctx context.Context, key string, data []byte) error {
	p, err := s.path(key)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0600)
}
func (s *localArtifacts) get(ctx context.Context, key string) ([]byte, error) {
	p, err := s.path(key)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}
func (s *localArtifacts) downloadURL(ctx context.Context, key string) (string, error) {
	return "", errors.New("local PDFs need a public HTTPS artifact origin for Lulu")
}
