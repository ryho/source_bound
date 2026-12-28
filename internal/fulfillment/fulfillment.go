package fulfillment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	printingpkg "sourcebound/internal/printing"
	snapshotpkg "sourcebound/internal/snapshot"
	storepkg "sourcebound/internal/store"
)

const fulfillmentTimeout = 25 * time.Second

const fulfillmentLease = 90 * time.Second

func (jobs *Service) RecordPayment(ctx context.Context, id, session string, subtotal, shipping, tax, total int64, address printingpkg.LuluAddress) error {
	return jobs.RecordPaymentWithRate(ctx, id, session, subtotal, shipping, tax, total, address, "", storepkg.Presentment{})
}

func (jobs *Service) RecordPaymentWithRate(ctx context.Context, id, session string, subtotal, shipping, tax, total int64, address printingpkg.LuluAddress, rate string, presentment storepkg.Presentment) error {
	err := jobs.Store.Update(ctx, "order", id, func(r *storepkg.StoredRecord) error {
		if r.Paid > 0 || r.Amount != subtotal || (r.Session != "" && r.Session != session) {
			return storepkg.ErrConflict
		}
		// Stripe may omit the phone from the Checkout event even when the
		// customer was created with it. Keep the number supplied with the quote.
		if address.Phone == "" {
			address.Phone = r.Address.Phone
		}
		validShipping := r.Shipping == shipping && len(r.ShippingChoices) == 0
		for _, choice := range r.ShippingChoices {
			if rate != "" && choice.StripeRate == rate && choice.Shipping == shipping {
				r.Shipping, r.Cost = choice.Shipping, choice.VendorCost
				r.ShippingLevel, r.ShippingName = choice.Level, choice.Name
				validShipping = true
				break
			}
		}
		r.Paid = time.Now().Unix()
		if jobs.OrderEmailFrom != "" {
			r.CustomerEmail = address.Email
		}
		r.Session = session
		r.Tax = tax
		r.Total = total
		r.Presentment = presentment
		if r.LuluStatus == "awaiting_payment" {
			if !validShipping || !address.Complete() || (r.Destination != "" && r.Destination != address.DestinationKey()) {
				reason := "Shipping contact information is incomplete."
				if !validShipping {
					reason = "The selected shipping rate did not match the quote."
				} else if r.Destination != "" && r.Destination != address.DestinationKey() {
					reason = "The shipping address changed after the quote."
				}
				markOrderReview(r, reason)
				r.Address = address
			} else {
				r.Address = address
			}
		}
		return nil
	})
	if errors.Is(err, storepkg.ErrConflict) || errors.Is(err, storepkg.ErrNotFound) {
		return nil
	}
	return err
}

type fulfillmentClaim struct {
	OrderID, snapshot string
	address           string
	shippingLevel     string
}

func (jobs *Service) ClaimFulfillment(ctx context.Context) (fulfillmentClaim, error) {
	rows, err := jobs.Store.ListWork(ctx, "fulfill")
	if err != nil {
		return fulfillmentClaim{}, err
	}
	submitting, e := jobs.Store.ListWork(ctx, "submitting")
	if e != nil {
		return fulfillmentClaim{}, e
	}
	for _, r := range submitting {
		if r.ClaimUntil <= time.Now().Unix() {
			rows = append(rows, r)
		}
	}
	for _, candidate := range rows {
		claim, err := jobs.ClaimOrder(ctx, candidate.ID)
		if err != nil {
			return claim, err
		}
		if claim.OrderID != "" {
			return claim, nil
		}
	}
	return fulfillmentClaim{}, nil
}

func (jobs *Service) FulfillNext(ctx context.Context) error {
	claim, err := jobs.ClaimFulfillment(ctx)
	if err != nil || claim.OrderID == "" {
		return err
	}
	return jobs.FulfillClaim(ctx, claim)
}

func (jobs *Service) FulfillClaim(ctx context.Context, claim fulfillmentClaim) error {
	work, cancel := context.WithTimeout(ctx, fulfillmentTimeout)
	defer cancel()
	var address printingpkg.LuluAddress
	err := json.Unmarshal([]byte(claim.address), &address)
	if jobs.EnforceLicense && err == nil {
		var job snapshotpkg.Job
		job, err = jobs.snapshots().Find(work, claim.snapshot)
		if err == nil && !job.CanDistribute(true) {
			err = errors.New("snapshot license review is required before fulfillment")
		}
	}
	var items []LuluLineItem
	if err == nil {
		items, err = jobs.luluOrderItems(work, claim.OrderID, claim.snapshot)
	}
	var jobID int64
	if err == nil {
		jobID, err = jobs.Lulu.Submit(work, claim.OrderID, items, address, claim.shippingLevel)
	}
	save, cancelSave := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelSave()
	if err != nil {
		log.Printf("Lulu order %s needs review: %v", claim.OrderID, err)
		saveErr := jobs.Store.Update(save, "order", claim.OrderID, func(r *storepkg.StoredRecord) error {
			if r.LuluStatus == "submitting" {
				markOrderReview(r, "Lulu fulfillment failed or its outcome could not be confirmed. Check Lulu before retrying.")
			}
			return nil
		})
		return saveErr
	}
	return jobs.SaveLuluJob(save, claim.OrderID, LuluJobStatus{ID: jobID}, "CREATED", 0)
}

func (jobs *Service) SaveLuluJob(ctx context.Context, id string, job LuluJobStatus, status string, expectedVersion int64) error {
	return jobs.Store.Update(ctx, "order", id, func(r *storepkg.StoredRecord) error {
		if expectedVersion != 0 && r.Version != expectedVersion {
			return storepkg.ErrConflict
		}
		if r.LuluID != 0 && r.LuluID != job.ID {
			return storepkg.ErrConflict
		}
		if expectedVersion == 0 && r.LuluID != 0 {
			// Reconciliation can record a job while its initial submission
			// request is still returning. Keep the reconciled status.
			return nil
		}
		if r.LuluStatus != "submitting" && r.LuluStatus != "needs_review" && r.LuluStatus != "submitted" {
			return storepkg.ErrConflict
		}
		r.LuluStatus = "submitted"
		r.LuluID = job.ID
		if paid := job.PaidCostCents(); paid > 0 {
			r.LuluPaidCents = paid
		}
		r.VendorStatus = status
		if status == "SHIPPED" {
			if shipments := job.shipments(); len(shipments) > 0 {
				r.Shipments = shipments
			}
		}
		if status == "REJECTED" || status == "CANCELED" {
			markOrderReview(r, "Lulu reported a rejected or canceled print job. Check the job in Lulu.")
		}
		r.RefreshAt = time.Now().Unix() + 60
		r.Address = printingpkg.LuluAddress{}
		return nil
	})
}

func (jobs *Service) RunFulfillment(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := jobs.FulfillNext(ctx); err != nil && ctx.Err() == nil {
			log.Printf("process fulfillment queue: %v", err)
		}
		if err := jobs.refreshNextLuluJob(ctx); err != nil && ctx.Err() == nil {
			log.Printf("refresh Lulu job: %v", err)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

type LuluJobStatus struct {
	ID         int64  `json:"id"`
	ExternalID string `json:"external_id"`
	Costs      struct {
		Currency string `json:"currency"`
		Total    string `json:"total_cost_incl_tax"`
	} `json:"costs"`
	Status struct {
		Name      string `json:"name"`
		LineItems []struct {
			Name     string          `json:"name"`
			Messages json.RawMessage `json:"messages"`
		} `json:"line_item_statuses"`
	} `json:"status"`
}

// Lulu reports the tax-inclusive job total and a state that confirms payment
// has cleared. Created and unpaid jobs can also include costs.
func (job LuluJobStatus) PaidCostCents() int64 {
	switch job.Status.Name {
	case "PRODUCTION_DELAYED", "PRODUCTION_READY", "IN_PRODUCTION", "SHIPPED":
		if job.Costs.Currency == "USD" {
			cents, err := printingpkg.DollarsToCents(job.Costs.Total)
			if err == nil {
				return cents
			}
		}
	}
	return 0
}

func (c *LuluConfig) LookupJob(ctx context.Context, orderID string, id int64) (LuluJobStatus, error) {
	var job LuluJobStatus
	token, err := c.AccessToken(ctx)
	if err != nil {
		return job, err
	}
	endpoint := c.ApiOrigin() + "/print-jobs/"
	if id > 0 {
		endpoint += strconv.FormatInt(id, 10) + "/"
	} else {
		endpoint += "?" + url.Values{"search": {orderID}, "page_size": {"50"}}.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return job, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if id > 0 {
		err = c.request(request, http.StatusOK, &job)
	} else {
		var response struct {
			Next    string          `json:"next"`
			Results []LuluJobStatus `json:"results"`
		}
		err = c.request(request, http.StatusOK, &response)
		if err == nil {
			if response.Next != "" {
				return job, errors.New("Lulu reconciliation search returned more than one page")
			}
			for _, match := range response.Results {
				if match.ExternalID == orderID {
					if job.ID != 0 {
						return job, errors.New("multiple Lulu jobs share this order reference")
					}
					job = match
				}
			}
		}
	}
	if err != nil {
		return job, err
	}
	if job.ID < 1 || job.ExternalID != orderID || job.Status.Name == "" || (id > 0 && id != job.ID) {
		return job, errors.New("no matching Lulu job was confirmed")
	}
	return job, nil
}

func (jobs *Service) refreshNextLuluJob(ctx context.Context) error {
	_, err := jobs.RefreshLuluOnce(ctx)
	return err
}

func (jobs *Service) RefreshLuluOnce(ctx context.Context) (bool, error) {
	rows, err := jobs.Store.ListWork(ctx, "poll")
	if err != nil {
		return false, err
	}
	for _, candidate := range rows {
		var claimed storepkg.StoredRecord
		err := jobs.Store.Update(ctx, "order", candidate.ID, func(r *storepkg.StoredRecord) error {
			if r.LuluStatus != "submitted" || r.LuluID == 0 || r.RefreshAt > time.Now().Unix() || r.VendorStatus == "SHIPPED" || r.VendorStatus == "CANCELED" || r.VendorStatus == "REJECTED" {
				return storepkg.ErrConflict
			}
			r.RefreshAt = time.Now().Unix() + 60
			claimed = *r
			claimed.Version++ // This update claims the poll and advances the version.
			return nil
		})
		if errors.Is(err, storepkg.ErrConflict) {
			continue
		}
		if err != nil {
			return false, err
		}
		job, err := jobs.Lulu.LookupJob(ctx, claimed.ID, claimed.LuluID)
		if err != nil {
			return false, fmt.Errorf("order %s: %w", claimed.ID, err)
		}
		err = jobs.SaveLuluJob(ctx, claimed.ID, job, job.Status.Name, claimed.Version)
		if errors.Is(err, storepkg.ErrConflict) {
			return true, nil
		}
		return true, err
	}
	return false, nil
}

func (jobs *Service) ClaimOrder(ctx context.Context, id string) (fulfillmentClaim, error) {
	c := jobs.Lulu
	var claim fulfillmentClaim
	err := jobs.Store.Update(ctx, "order", id, func(r *storepkg.StoredRecord) error {
		if r.LuluStatus == "submitting" && r.ClaimUntil <= time.Now().Unix() {
			markOrderReview(r, "A Lulu submission timed out. Check Lulu before retrying.")
			return nil
		}
		if r.LuluStatus != "awaiting_payment" || r.Paid == 0 || !r.Address.Complete() || (c.GeneratedFiles() && !printingpkg.SupportedPrintPackage(r.Package)) {
			return storepkg.ErrConflict
		}
		r.LuluStatus = "submitting"
		r.ClaimUntil = time.Now().Add(fulfillmentLease).Unix()
		b, e := json.Marshal(r.Address)
		claim = fulfillmentClaim{OrderID: r.ID, snapshot: r.Snapshot, address: string(b), shippingLevel: r.ShippingLevel}
		return e
	})
	if errors.Is(err, storepkg.ErrConflict) {
		return fulfillmentClaim{}, nil
	}
	if err != nil {
		return claim, err
	}
	return claim, nil
}
