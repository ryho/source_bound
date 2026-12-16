package main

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
)

const fulfillmentTimeout = 25 * time.Second
const fulfillmentLease = 90 * time.Second

func (jobs *repositoryJobs) recordPayment(ctx context.Context, id, session string, subtotal, shipping, tax, total int64, address luluAddress) error {
	return jobs.recordPaymentWithRate(ctx, id, session, subtotal, shipping, tax, total, address, "")
}

func (jobs *repositoryJobs) recordPaymentWithRate(ctx context.Context, id, session string, subtotal, shipping, tax, total int64, address luluAddress, rate string) error {
	err := jobs.store.update(ctx, "order", id, func(r *storedRecord) error {
		if r.Paid > 0 || r.Amount != subtotal || (r.Session != "" && r.Session != session) {
			return errConflict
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
		r.Session = session
		r.Tax = tax
		r.Total = total
		if r.LuluStatus == "awaiting_payment" {
			if !validShipping || !address.complete() || (r.Destination != "" && r.Destination != address.destinationKey()) {
				reason := "Shipping contact information is incomplete."
				if !validShipping {
					reason = "The selected shipping rate did not match the quote."
				} else if r.Destination != "" && r.Destination != address.destinationKey() {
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
	if errors.Is(err, errConflict) || errors.Is(err, errNotFound) {
		return nil
	}
	return err
}

type fulfillmentClaim struct {
	orderID, snapshot string
	address           string
	shippingLevel     string
}

func (jobs *repositoryJobs) claimFulfillment(ctx context.Context) (fulfillmentClaim, error) {
	rows, err := jobs.store.listWork(ctx, "fulfill")
	if err != nil {
		return fulfillmentClaim{}, err
	}
	submitting, e := jobs.store.listWork(ctx, "submitting")
	if e != nil {
		return fulfillmentClaim{}, e
	}
	for _, r := range submitting {
		if r.ClaimUntil <= time.Now().Unix() {
			rows = append(rows, r)
		}
	}
	for _, candidate := range rows {
		claim, err := jobs.claimOrder(ctx, candidate.ID)
		if err != nil {
			return claim, err
		}
		if claim.orderID != "" {
			return claim, nil
		}
	}
	return fulfillmentClaim{}, nil
}
func (jobs *repositoryJobs) fulfillNext(ctx context.Context) error {
	claim, err := jobs.claimFulfillment(ctx)
	if err != nil || claim.orderID == "" {
		return err
	}
	return jobs.fulfillClaim(ctx, claim)
}
func (jobs *repositoryJobs) fulfillClaim(ctx context.Context, claim fulfillmentClaim) error {
	work, cancel := context.WithTimeout(ctx, fulfillmentTimeout)
	defer cancel()
	var address luluAddress
	err := json.Unmarshal([]byte(claim.address), &address)
	if jobs.enforceLicense && err == nil {
		var job repositoryJob
		job, err = jobs.find(work, claim.snapshot)
		if err == nil && !job.canDistribute(true) {
			err = errors.New("snapshot license review is required before fulfillment")
		}
	}
	var items []luluLineItem
	if err == nil {
		items, err = jobs.luluOrderItems(work, claim.orderID, claim.snapshot)
	}
	var jobID int64
	if err == nil {
		jobID, err = jobs.checkout.lulu.submit(work, claim.orderID, items, address, claim.shippingLevel)
	}
	save, cancelSave := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelSave()
	if err != nil {
		log.Printf("Lulu order %s needs review: %v", claim.orderID, err)
		saveErr := jobs.store.update(save, "order", claim.orderID, func(r *storedRecord) error {
			if r.LuluStatus == "submitting" {
				markOrderReview(r, "Lulu fulfillment failed or its outcome could not be confirmed. Check Lulu before retrying.")
			}
			return nil
		})
		return saveErr
	}
	return jobs.saveLuluJob(save, claim.orderID, luluJobStatus{ID: jobID}, "CREATED", 0)
}

func (jobs *repositoryJobs) saveLuluJob(ctx context.Context, id string, job luluJobStatus, status string, expectedVersion int64) error {
	return jobs.store.update(ctx, "order", id, func(r *storedRecord) error {
		if expectedVersion != 0 && r.Version != expectedVersion {
			return errConflict
		}
		if r.LuluID != 0 && r.LuluID != job.ID {
			return errConflict
		}
		if expectedVersion == 0 && r.LuluID != 0 {
			// Reconciliation can record a job while its initial submission
			// request is still returning. Keep the reconciled status.
			return nil
		}
		if r.LuluStatus != "submitting" && r.LuluStatus != "needs_review" && r.LuluStatus != "submitted" {
			return errConflict
		}
		r.LuluStatus = "submitted"
		r.LuluID = job.ID
		if paid := job.paidCostCents(); paid > 0 {
			r.LuluPaidCents = paid
		}
		r.VendorStatus = status
		if status == "REJECTED" || status == "CANCELED" {
			markOrderReview(r, "Lulu reported a rejected or canceled print job. Check the job in Lulu.")
		}
		r.RefreshAt = time.Now().Unix() + 60
		r.Address = luluAddress{}
		return nil
	})
}
func (jobs *repositoryJobs) runFulfillment(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := jobs.fulfillNext(ctx); err != nil && ctx.Err() == nil {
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

type luluJobStatus struct {
	ID         int64  `json:"id"`
	ExternalID string `json:"external_id"`
	Costs      struct {
		Currency string `json:"currency"`
		Total    string `json:"total_cost_incl_tax"`
	} `json:"costs"`
	Status struct {
		Name string `json:"name"`
	} `json:"status"`
}

// Lulu reports the tax-inclusive job total and a state that confirms payment
// has cleared. Created and unpaid jobs can also include costs.
func (job luluJobStatus) paidCostCents() int64 {
	switch job.Status.Name {
	case "PRODUCTION_DELAYED", "PRODUCTION_READY", "IN_PRODUCTION", "SHIPPED":
		if job.Costs.Currency == "USD" {
			cents, err := dollarsToCents(job.Costs.Total)
			if err == nil {
				return cents
			}
		}
	}
	return 0
}

func (c *luluConfig) lookupJob(ctx context.Context, orderID string, id int64) (luluJobStatus, error) {
	var job luluJobStatus
	token, err := c.accessToken(ctx)
	if err != nil {
		return job, err
	}
	endpoint := c.apiOrigin() + "/print-jobs/"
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
			Results []luluJobStatus `json:"results"`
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

func (jobs *repositoryJobs) refreshNextLuluJob(ctx context.Context) error {
	_, err := jobs.refreshLuluOnce(ctx)
	return err
}
func (jobs *repositoryJobs) refreshLuluOnce(ctx context.Context) (bool, error) {
	rows, err := jobs.store.listWork(ctx, "poll")
	if err != nil {
		return false, err
	}
	for _, candidate := range rows {
		var claimed storedRecord
		err := jobs.store.update(ctx, "order", candidate.ID, func(r *storedRecord) error {
			if r.LuluStatus != "submitted" || r.LuluID == 0 || r.RefreshAt > time.Now().Unix() || r.VendorStatus == "SHIPPED" || r.VendorStatus == "CANCELED" || r.VendorStatus == "REJECTED" {
				return errConflict
			}
			r.RefreshAt = time.Now().Unix() + 60
			claimed = *r
			claimed.Version++ // This update claims the poll and advances the version.
			return nil
		})
		if errors.Is(err, errConflict) {
			continue
		}
		if err != nil {
			return false, err
		}
		job, err := jobs.checkout.lulu.lookupJob(ctx, claimed.ID, claimed.LuluID)
		if err != nil {
			return false, fmt.Errorf("order %s: %w", claimed.ID, err)
		}
		err = jobs.saveLuluJob(ctx, claimed.ID, job, job.Status.Name, claimed.Version)
		if errors.Is(err, errConflict) {
			return true, nil
		}
		return true, err
	}
	return false, nil
}

func (jobs *repositoryJobs) claimOrder(ctx context.Context, id string) (fulfillmentClaim, error) {
	c := jobs.checkout.lulu
	var claim fulfillmentClaim
	err := jobs.store.update(ctx, "order", id, func(r *storedRecord) error {
		if r.LuluStatus == "submitting" && r.ClaimUntil <= time.Now().Unix() {
			markOrderReview(r, "A Lulu submission timed out. Check Lulu before retrying.")
			return nil
		}
		if r.LuluStatus != "awaiting_payment" || r.Paid == 0 || !r.Address.complete() || (c.generatedFiles() && !supportedPrintPackage(r.Package)) {
			return errConflict
		}
		r.LuluStatus = "submitting"
		r.ClaimUntil = time.Now().Add(fulfillmentLease).Unix()
		b, e := json.Marshal(r.Address)
		claim = fulfillmentClaim{orderID: r.ID, snapshot: r.Snapshot, address: string(b), shippingLevel: r.ShippingLevel}
		return e
	})
	if errors.Is(err, errConflict) {
		return fulfillmentClaim{}, nil
	}
	if err != nil {
		return claim, err
	}
	return claim, nil
}
