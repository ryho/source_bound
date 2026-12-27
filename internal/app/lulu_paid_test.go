package app

import (
	"testing"

	storepkg "sourcebound/internal/store"
)

func TestOrderDisplaysLuluPaidTotal(t *testing.T) {
	order := orderFromRecord(storepkg.StoredRecord{Cost: 3900, LuluPaidCents: 4071})
	if order.LuluPaid != "$40.71" {
		t.Fatalf("expected final Lulu total, got %q", order.LuluPaid)
	}
}
