package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
)

func markOrderReview(r *storedRecord, reason string) {
	if r.LuluStatus != "needs_review" {
		r.ReviewNotifiedAt = 0
		r.ReviewClaimUntil = 0
	}
	r.LuluStatus = "needs_review"
	r.ReviewReason = reason
}

func (jobs *repositoryJobs) notifyOrderReview(ctx context.Context, id string) error {
	topic := os.Getenv("SOURCEBOUND_REVIEW_TOPIC")
	if topic == "" {
		return nil
	}
	var r storedRecord
	err := jobs.store.update(ctx, "order", id, func(current *storedRecord) error {
		if current.Paid == 0 || current.LuluStatus != "needs_review" || current.ReviewNotifiedAt != 0 || current.ReviewClaimUntil > time.Now().Unix() {
			return errConflict
		}
		current.ReviewClaimUntil = time.Now().Add(time.Minute).Unix()
		r = *current
		return nil
	})
	if errors.Is(err, errConflict) {
		return nil
	}
	if err != nil {
		return err
	}
	var reason = r.ReviewReason
	if reason == "" {
		reason = "The order requires fulfillment review."
	}
	message := fmt.Sprintf("A paid Source Bound order needs review.\n\nOrder: %s\nRepository: %s\nReason: %s\nPrinting: on hold\n\nReview orders: %s/admin/orders", r.ID, r.Repository, reason, strings.TrimRight(os.Getenv("SOURCEBOUND_PUBLIC_URL"), "/"))
	if err := publishNotification(ctx, topic, "Source Bound - Order needs review", message); err != nil {
		return err
	}
	err = jobs.store.update(ctx, "order", id, func(current *storedRecord) error {
		if current.LuluStatus != "needs_review" || current.ReviewNotifiedAt != 0 {
			return errConflict
		}
		current.ReviewNotifiedAt = time.Now().Unix()
		current.ReviewClaimUntil = 0
		return nil
	})
	if errors.Is(err, errConflict) {
		return nil
	}
	return err
}

// Publish with the SDK's request signer; the stream retries failures. A crash
// after Publish and before the marker is saved can produce a duplicate email.
func publishNotification(ctx context.Context, topic, subject, message string) error {
	parts := strings.Split(topic, ":")
	if len(parts) < 6 || parts[0] != "arn" || parts[2] != "sns" || parts[3] == "" {
		return errors.New("invalid notification topic ARN")
	}
	region := parts[3]
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
	if err != nil {
		return err
	}
	creds, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return err
	}
	form := url.Values{"Action": {"Publish"}, "Version": {"2010-03-31"}, "TopicArn": {topic}, "Subject": {subject}, "Message": {message}}.Encode()
	endpoint := "https://sns." + region + ".amazonaws.com/"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hash := sha256.Sum256([]byte(form))
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, hex.EncodeToString(hash[:]), "sns", region, time.Now()); err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("SNS notification returned HTTP %d", resp.StatusCode)
	}
	return nil
}
