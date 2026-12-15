package main

import "testing"

func TestLuluPaidAmountUsesPaidJobTotal(t *testing.T) {
	var job luluJobStatus
	job.Costs.Currency, job.Costs.Total = "USD", "40.71"
	job.Status.Name = "UNPAID"
	if job.paidCostCents() != 0 {
		t.Fatal("unpaid job displayed as paid")
	}
	job.Status.Name = "SHIPPED"
	order := orderFromRecord(storedRecord{Cost: 3900, LuluPaidCents: job.paidCostCents()})
	if order.LuluPaid != "$40.71" {
		t.Fatalf("expected final Lulu total, got %q", order.LuluPaid)
	}
	job.Costs.Currency = "EUR"
	if job.paidCostCents() != 0 {
		t.Fatal("foreign currency displayed as USD")
	}
}
