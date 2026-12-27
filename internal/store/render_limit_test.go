package store

import (
	"context"
	"crypto/rand"
	"os"
	"testing"
	"time"
)

func TestDynamoRenderLimit(t *testing.T) {
	endpoint := os.Getenv("SOURCEBOUND_TEST_DYNAMODB_ENDPOINT")
	if endpoint == "" {
		t.Skip("DynamoDB Local endpoint not configured")
	}
	t.Setenv("SOURCEBOUND_DYNAMODB_ENDPOINT", endpoint)
	t.Setenv("SOURCEBOUND_DYNAMODB_TABLE", "sourcebound-render-test-"+rand.Text())
	ctx := context.Background()
	store, err := OpenDynamo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 15, 12, 10, 0, 0, time.UTC)
	check := func(source string, at time.Time, expected time.Duration) {
		t.Helper()
		got, err := store.ReserveRender(ctx, source, at)
		if err != nil || got != expected {
			t.Fatalf("reserve render: got %v, %v; want %v", got, err, expected)
		}
	}
	for range RendersPerSourceHour {
		check("same-source", now, 0)
	}
	check("same-source", now, 50*time.Minute)
	check("same-source", now.Add(time.Hour), 0)
	for range RendersPerDay - RendersPerSourceHour - 1 {
		check(rand.Text(), now, 0)
	}
	check("different-source", now, 11*time.Hour+50*time.Minute)
	check("different-source", now.Add(24*time.Hour), 0)
}

func TestRenderSource(t *testing.T) {
	if RateLimitSource("192.0.2.1:1234") != RateLimitSource("192.0.2.1") ||
		RateLimitSource("[2001:db8::1]:1234") != RateLimitSource("2001:db8::2") ||
		RateLimitSource("192.0.2.1") == RateLimitSource("192.0.2.2") {
		t.Fatal("source address is not grouped consistently")
	}
}
