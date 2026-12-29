package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	editionpkg "sourcebound/internal/edition"
	licensepkg "sourcebound/internal/license"
	printingpkg "sourcebound/internal/printing"
)

var ErrNotFound = errors.New("record not found")

var ErrConflict = errors.New("record changed concurrently")

const unusedQuoteRetention = 24 * time.Hour

type OptionalTimestamp struct {
	Int64 int64
	Valid bool
}

// Each snapshot and order is an independently versioned aggregate. Payment and
// fulfillment state share one order item, so their transitions are atomic.
type StoredRecord struct {
	RepositoryDescription                                   *string          `json:"repository_description,omitempty"`
	ApprovalEmails                                          map[string]int64 `json:"approval_emails,omitempty"`
	Presentment                                             Presentment      `json:"presentment,omitzero"`
	CustomerEmail                                           string           `json:"customer_email,omitempty"`
	ConfirmationSentAt, ShippingSentAt, EmailClaimUntil     int64
	FeaturedIDs                                             []string                `json:"featured_ids,omitempty"`
	FeaturedItemCopy                                        map[string]FeaturedCopy `json:"featured_item_copy,omitempty"`
	ID, Kind, Repository, Snapshot, Status, Message         string
	Branch, SHA, CommitDate                                 string
	Created, Finished, Lease, Attempt                       int64
	SourceFiles, SkippedFiles                               int
	Options                                                 editionpkg.EditionOptions
	Omitted                                                 []string
	PrintPages                                              []int
	Prefix                                                  string
	RebuildBackup                                           string
	License                                                 licensepkg.LicenseAssessment
	Reviewed, AtCost, ReviewAtCostOnly                      bool
	ReviewBasis                                             string
	ReviewedAt                                              int64
	Volumes                                                 []int
	Amount, Shipping, Tax, Total, Cost                      int64
	Destination, Session, LuluStatus, Package, VendorStatus string
	ShippingLevel                                           string
	ShippingName                                            string
	Shipments                                               []printingpkg.Shipment
	ShippingChoices                                         []printingpkg.QuotedShipping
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
	Address                                                 printingpkg.LuluAddress
	Version                                                 int64 `json:"-"`
}

type DynamoStore struct {
	Client *dynamodb.Client
	Table  string
}

func OpenDynamo(ctx context.Context) (*DynamoStore, error) {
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
	s := &DynamoStore{Client: client, Table: table}
	if endpoint != "" {
		definitions := []types.AttributeDefinition{
			{AttributeName: aws.String("pk"), AttributeType: types.ScalarAttributeTypeS},
			{AttributeName: aws.String("created"), AttributeType: types.ScalarAttributeTypeN},
		}
		var indexes []types.GlobalSecondaryIndex
		for _, attribute := range []string{"kind", "repoKey", "work", "mail"} {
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

func RecordKey(kind, id string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{"pk": &types.AttributeValueMemberS{Value: kind + "#" + id}}
}

func decodeRecord(item map[string]types.AttributeValue) (StoredRecord, error) {
	var r StoredRecord
	if len(item) == 0 {
		return r, ErrNotFound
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

func (s *DynamoStore) Get(ctx context.Context, kind, id string) (StoredRecord, error) {
	out, err := s.Client.GetItem(ctx, &dynamodb.GetItemInput{TableName: &s.Table, Key: RecordKey(kind, id), ConsistentRead: aws.Bool(true)})
	if err != nil {
		return StoredRecord{}, err
	}
	return decodeRecord(out.Item)
}

func (s *DynamoStore) Put(ctx context.Context, r *StoredRecord) error {
	return s.putRecord(ctx, r, nil)
}

func (s *DynamoStore) PutOrder(ctx context.Context, order *StoredRecord) error {
	snapshot, err := s.Get(ctx, "snapshot", order.Snapshot)
	if err != nil {
		return err
	}
	if snapshot.Status != "ready" {
		return ErrConflict
	}
	if order.Version == 0 {
		order.Options.BookTitle = snapshot.Options.BookTitle
	}
	return s.putRecord(ctx, order, &snapshot)
}

func (s *DynamoStore) putRecord(ctx context.Context, r *StoredRecord, snapshot *StoredRecord) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(data) > 350000 {
		return errors.New("snapshot metadata exceeds DynamoDB item budget")
	}
	item := RecordKey(r.Kind, r.ID)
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
	if mail := r.PendingEmail(); mail != "" {
		item["mail"] = &types.AttributeValueMemberS{Value: mail}
	}
	if work := RecordWork(*r); work != "" {
		item["work"] = &types.AttributeValueMemberS{Value: work}
	}
	input := &dynamodb.PutItemInput{TableName: &s.Table, Item: item, ConditionExpression: aws.String("attribute_not_exists(pk)")}
	if r.Version > 0 {
		input.ConditionExpression = aws.String("version = :v")
		input.ExpressionAttributeValues = map[string]types.AttributeValue{":v": &types.AttributeValueMemberN{Value: fmt.Sprint(r.Version)}}
	}
	if snapshot == nil {
		_, err = s.Client.PutItem(ctx, input)
	} else {
		_, err = s.Client.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
			TransactItems: []types.TransactWriteItem{
				{ConditionCheck: &types.ConditionCheck{
					TableName: &s.Table, Key: RecordKey("snapshot", snapshot.ID),
					ConditionExpression:       aws.String("version = :v"),
					ExpressionAttributeValues: map[string]types.AttributeValue{":v": &types.AttributeValueMemberN{Value: fmt.Sprint(snapshot.Version)}},
				}},
				{Put: &types.Put{TableName: &s.Table, Item: item, ConditionExpression: input.ConditionExpression, ExpressionAttributeValues: input.ExpressionAttributeValues}},
			},
		})
		var canceled *types.TransactionCanceledException
		if errors.As(err, &canceled) {
			for _, reason := range canceled.CancellationReasons {
				if code := aws.ToString(reason.Code); code == "ConditionalCheckFailed" || code == "TransactionConflict" {
					return ErrConflict
				}
			}
		}
	}
	var conflict *types.ConditionalCheckFailedException
	if errors.As(err, &conflict) {
		return ErrConflict
	}
	if err == nil {
		r.Version++
	}
	return err
}

func (s *DynamoStore) Update(ctx context.Context, kind, id string, change func(*StoredRecord) error) error {
	for i := 0; i < 12; i++ {
		r, err := s.Get(ctx, kind, id)
		if err != nil {
			return err
		}
		if err = change(&r); err != nil {
			return err
		}
		err = s.Put(ctx, &r)
		if !errors.Is(err, ErrConflict) {
			return err
		}
	}
	return ErrConflict
}

func (s *DynamoStore) List(ctx context.Context, kind string) ([]StoredRecord, error) {
	var records []StoredRecord
	var key map[string]types.AttributeValue
	for {
		out, err := s.Client.Query(ctx, &dynamodb.QueryInput{TableName: &s.Table, IndexName: aws.String("by-kind"), KeyConditionExpression: aws.String("kind = :k"), ExpressionAttributeValues: map[string]types.AttributeValue{":k": &types.AttributeValueMemberS{Value: kind}}, ExclusiveStartKey: key})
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

func (s *DynamoStore) Ping(ctx context.Context) error {
	_, err := s.Client.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: &s.Table})
	return err
}

type LocalArtifacts struct{ Dir string }

func (s *LocalArtifacts) Path(key string) (string, error) {
	if filepath.IsAbs(key) || strings.Contains(key, "..") {
		return "", errors.New("invalid artifact key")
	}
	return filepath.Join(s.Dir, filepath.FromSlash(key)), nil
}

func (s *LocalArtifacts) Put(ctx context.Context, key string, data []byte) error {
	p, err := s.Path(key)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0600)
}

func (s *LocalArtifacts) Get(ctx context.Context, key string) ([]byte, error) {
	p, err := s.Path(key)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

func (s *LocalArtifacts) DownloadURL(ctx context.Context, key string) (string, error) {
	return "", errors.New("local PDFs need a public HTTPS artifact origin for Lulu")
}
