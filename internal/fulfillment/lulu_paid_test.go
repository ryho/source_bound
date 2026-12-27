package fulfillment

import "testing"

func TestLuluPaidAmountUsesPaidJobTotal(t *testing.T) {
	var job LuluJobStatus
	job.Costs.Currency, job.Costs.Total = "USD", "40.71"
	job.Status.Name = "UNPAID"
	if job.PaidCostCents() != 0 {
		t.Fatal("unpaid job displayed as paid")
	}
	job.Status.Name = "SHIPPED"
	if got := job.PaidCostCents(); got != 4071 {
		t.Fatalf("expected final Lulu total, got %d cents", got)
	}
	job.Costs.Currency = "EUR"
	if job.PaidCostCents() != 0 {
		t.Fatal("foreign currency displayed as USD")
	}
}
