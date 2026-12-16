package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"runtime/debug"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-lambda-go/lambda"
	"github.com/awslabs/aws-lambda-go-api-proxy/httpadapter"
)

// buildSHA is set by scripts/build-lambda.sh when producing a deployable binary.
var buildSHA = ""

func currentServiceSHA() string {
	if buildSHA != "" {
		return buildSHA
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && setting.Value != "" {
				return setting.Value
			}
		}
	}
	return "development"
}

func serveLambda() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	jobs, err := openApplication(ctx)
	if err != nil {
		return err
	}
	handler := newLambdaHandler(jobs, apiHandler(jobs))
	lambda.Start(handler)
	return nil
}

// API Gateway HTTP API, DynamoDB Streams, and scheduled events use the same
// executable. No background goroutines survive an invocation.
func newLambdaHandler(jobs *repositoryJobs, handler http.Handler) func(context.Context, json.RawMessage) (any, error) {
	adapter := httpadapter.NewV2(handler)
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var envelope struct {
			Version string `json:"version"`
			Source  string `json:"source"`
			Records []struct {
				EventSource string `json:"eventSource"`
			} `json:"Records"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return nil, err
		}
		if envelope.Version == "2.0" {
			var request events.APIGatewayV2HTTPRequest
			if err := json.Unmarshal(raw, &request); err != nil {
				return nil, err
			}
			return adapter.ProxyWithContext(ctx, request)
		}
		if envelope.Source == "aws.events" {
			return nil, jobs.refreshOrders(ctx)
		}
		if len(envelope.Records) > 0 && envelope.Records[0].EventSource == "aws:dynamodb" {
			var event events.DynamoDBEvent
			if err := json.Unmarshal(raw, &event); err != nil {
				return nil, err
			}
			for _, entry := range event.Records {
				value, ok := entry.Change.NewImage["data"]
				if !ok {
					continue
				}
				var r storedRecord
				if err := json.Unmarshal([]byte(value.String()), &r); err != nil {
					return nil, err
				}
				if err := jobs.processRecord(ctx, r); err != nil {
					return nil, fmt.Errorf("record %s: %w", r.ID, err)
				}
			}
			return nil, nil
		}
		return nil, errors.New("unsupported Lambda event")
	}
}

func (jobs *repositoryJobs) processRecord(ctx context.Context, r storedRecord) error {
	switch {
	case r.Kind == "order" && r.Paid > 0 && r.LuluStatus == "needs_review" && r.ReviewNotifiedAt == 0:
		return jobs.notifyOrderReview(ctx, r.ID)
	case r.Kind == "snapshot" && r.Status == "failed" && r.FailureNotifiedAt == 0:
		return jobs.notifySnapshotFailure(ctx, r.ID, publishNotification)
	case r.Kind == "snapshot" && r.Status == "queued":
		claim, err := jobs.claimSnapshot(ctx, r.ID)
		if errors.Is(err, errConflict) {
			current, e := jobs.store.get(ctx, "snapshot", r.ID)
			if e != nil {
				return e
			}
			if current.Status == "ready" || current.Status == "failed" {
				return nil
			}
			return err
		}
		if err != nil {
			return err
		}
		jobs.process(ctx, jobs.github, claim)
		saved, err := jobs.store.get(ctx, "snapshot", r.ID)
		if err != nil {
			return err
		}
		if saved.Status != "ready" && saved.Status != "failed" {
			return errors.New("snapshot was not published; retry required")
		}
		return nil
	case r.Kind == "order" && r.Paid > 0 && r.LuluStatus == "awaiting_payment" && r.Address.complete():
		if jobs.checkout == nil || jobs.checkout.lulu == nil {
			return errors.New("Lulu credentials are required to fulfill paid order")
		}
		claim, err := jobs.claimOrder(ctx, r.ID)
		if err != nil {
			return err
		}
		if claim.orderID == "" {
			return nil
		}
		return jobs.fulfillClaim(ctx, claim)
	}
	return nil
}

func (jobs *repositoryJobs) refreshOrders(ctx context.Context) error {
	// Retry reviews whose notification could not be delivered by the stream worker.
	if os.Getenv("SOURCEBOUND_REVIEW_TOPIC") != "" {
		rows, err := jobs.store.listWork(ctx, "review")
		if err != nil {
			return err
		}
		for _, r := range rows {
			if err := jobs.notifyOrderReview(ctx, r.ID); err != nil {
				log.Printf("Review notification for order %s failed: %v", r.ID, err)
			}
		}
	}
	if jobs.checkout == nil || jobs.checkout.lulu == nil {
		return nil
	}
	// Only submitted or interrupted orders appear in these sparse work indexes.
	for i := 0; i < 25; i++ {
		did, err := jobs.refreshLuluOnce(ctx)
		if err != nil {
			return err
		}
		if !did {
			break
		}
	}
	rows, err := jobs.store.listWork(ctx, "submitting")
	if err != nil {
		return err
	}
	for _, r := range rows {
		if r.ClaimUntil <= time.Now().Unix() {
			if _, err := jobs.claimOrder(ctx, r.ID); err != nil {
				return err
			}
		}
	}
	return nil
}
