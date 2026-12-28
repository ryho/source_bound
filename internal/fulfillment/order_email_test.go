package fulfillment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	printingpkg "sourcebound/internal/printing"
	storepkg "sourcebound/internal/store"
	"sourcebound/internal/testutil"
)

func TestOrderEmails(t *testing.T) {
	ctx := context.Background()
	order := storepkg.StoredRecord{Kind: "order", ID: "order", OrderViewToken: "private", Version: 1, Amount: 1000, Shipping: 500, LuluStatus: "awaiting_payment"}
	client := &http.Client{Transport: testutil.RoundTripper(func(req *http.Request) (*http.Response, error) {
		switch req.Header.Get("X-Amz-Target") {
		case "DynamoDB_20120810.GetItem":
			raw, _ := json.Marshal(order)
			return testutil.JSONResponse(200, fmt.Sprintf(`{"Item":{"data":{"S":%q},"version":{"N":"%d"}}}`, raw, order.Version)), nil
		case "DynamoDB_20120810.PutItem":
			var put struct{ Item map[string]struct{ S string } }
			if err := json.NewDecoder(req.Body).Decode(&put); err != nil {
				t.Fatal(err)
			}
			order = storepkg.StoredRecord{}
			if err := json.Unmarshal([]byte(put.Item["data"].S), &order); err != nil {
				t.Fatal(err)
			}
			order.Version++
			return testutil.JSONResponse(200, "{}"), nil
		}
		t.Fatal("unexpected request")
		return nil, nil
	})}
	jobs := &Service{Store: &storepkg.DynamoStore{Table: "orders", Client: dynamodb.New(dynamodb.Options{Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""), HTTPClient: client})}, OrderEmailFrom: "orders@usesourcebound.com", PublicURL: "https://usesourcebound.com"}
	for range 2 {
		if err := jobs.RecordPayment(ctx, order.ID, "session", 1000, 500, 0, 1500, printingpkg.LuluAddress{Email: "buyer@example.com"}); err != nil {
			t.Fatal(err)
		}
	}
	if order.PendingEmail() != "pending" {
		t.Fatal("payment did not queue confirmation")
	}
	calls := 0
	send := func(_ context.Context, from, to, subject, plain, html string) error {
		calls++
		if from != jobs.OrderEmailFrom || to != "buyer@example.com" || !strings.Contains(plain, "https://usesourcebound.com/order.html?id=order#token=private") || !strings.Contains(html, "#token=private") {
			t.Fatal("wrong recipient or private link")
		}
		if calls == 1 {
			if !strings.Contains(plain, "$15.00") || !strings.Contains(subject, "confirmed") || strings.Contains(plain, "Tracking number") {
				t.Fatal("wrong confirmation")
			}
		} else {
			if !strings.Contains(subject, "shipped") || !strings.Contains(plain, "ABC123") || !strings.Contains(html, "https://carrier.example/ABC123") {
				t.Fatal("missing tracking")
			}
			if calls == 2 {
				return errors.New("try again")
			}
		}
		return nil
	}
	for range 2 {
		if err := jobs.SendOrderEmail(ctx, order.ID, send); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 || order.ConfirmationSentAt == 0 || order.PendingEmail() != "" {
		t.Fatal("confirmation replayed")
	}
	var job LuluJobStatus
	if err := json.Unmarshal([]byte(`{"id":42,"status":{"name":"SHIPPED","line_item_statuses":[{"name":"SHIPPED","messages":{"tracking_id":"ABC123","tracking_urls":["https://carrier.example/ABC123"]}}]}}`), &job); err != nil {
		t.Fatal(err)
	}
	if err := jobs.SaveLuluJob(ctx, order.ID, job, "SHIPPED", order.Version); err != nil {
		t.Fatal(err)
	}
	if order.Address.Email != "" || order.PendingEmail() != "pending" {
		t.Fatal("shipment did not queue email")
	}
	if err := jobs.SendOrderEmail(ctx, order.ID, send); err == nil {
		t.Fatal("expected failure")
	}
	if err := jobs.SendOrderEmail(ctx, order.ID, send); err != nil || calls != 2 {
		t.Fatal("retry ignored lease")
	}
	order.EmailClaimUntil = time.Now().Unix() - 1
	for range 2 {
		if err := jobs.SendOrderEmail(ctx, order.ID, send); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 3 || order.ShippingSentAt == 0 || order.CustomerEmail != "" || order.PendingEmail() != "" {
		t.Fatal("shipment not finalized")
	}
}

func TestConfirmationUsesLocalPayment(t *testing.T) {
	jobs := Service{PublicURL: "https://usesourcebound.com"}
	for _, tc := range []struct {
		currency string
		amount   int64
		want     string
	}{
		{"gbp", 2204, "GBP 22.04"}, {"jpy", 3200, "JPY 3200"}, {"usd", 2711, "$27.11"}, {"", 0, "$27.11"},
	} {
		order := storepkg.StoredRecord{Paid: 1, Total: 2711, Presentment: storepkg.Presentment{Currency: tc.currency, Amount: tc.amount}}
		plain, html, err := jobs.orderMessage(order).render()
		if err != nil || !strings.Contains(plain, tc.want) || !strings.Contains(html, tc.want) {
			t.Fatalf("expected %s in both confirmation formats", tc.want)
		}
	}
}
