package main

import (
	"context"
	"database/sql"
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

func (jobs *repositoryJobs) recordPayment(ctx context.Context, orderID, sessionID string, subtotal, shipping, tax, total int64, address luluAddress) error {
	tx, err := jobs.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var luluStatus sql.NullString
	var quotedDestination string
	err = tx.QueryRowContext(ctx, jobs.db.bind(`
		UPDATE print_orders SET paid_at = unixepoch(), stripe_session_id = ?, tax_cents = ?, total_cents = ?
		WHERE id = ? AND amount_cents = ? AND shipping_cents = ? AND paid_at IS NULL
		  AND (stripe_session_id IS NULL OR stripe_session_id = ?)
		RETURNING lulu_status, quoted_destination`), sessionID, tax, total, orderID, subtotal, shipping, sessionID).Scan(&luluStatus, &quotedDestination)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if luluStatus.String == "awaiting_payment" {
		if !address.complete() || (quotedDestination != "" && quotedDestination != address.destinationKey()) {
			if _, err := tx.ExecContext(ctx, jobs.db.bind(`UPDATE print_orders SET lulu_status = 'needs_review' WHERE id = ?`), orderID); err != nil {
				return err
			}
		} else {
			data, err := json.Marshal(address)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, jobs.db.bind(`INSERT INTO fulfillment_queue (order_id, address) VALUES (?, ?)`), orderID, string(data)); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

type fulfillmentClaim struct {
	orderID, snapshot string
	address           string
}

func (jobs *repositoryJobs) claimFulfillment(ctx context.Context) (fulfillmentClaim, error) {
	c := jobs.checkout.lulu
	var packageID string
	if c.generatedFiles() {
		packageID = c.packageID
	}
	tx, err := jobs.db.BeginTx(ctx, nil)
	if err != nil {
		return fulfillmentClaim{}, err
	}
	defer tx.Rollback()
	// A crashed or timed-out sender may already have created the Lulu job.
	// Mark the lease for reconciliation and never submit it again automatically.
	if _, err := tx.ExecContext(ctx, jobs.db.bind(`
		UPDATE print_orders SET lulu_status = 'needs_review'
		WHERE lulu_status = 'submitting' AND id IN
			(SELECT order_id FROM fulfillment_queue WHERE claim_until <= unixepoch())`)); err != nil {
		return fulfillmentClaim{}, err
	}
	lock := ""
	if jobs.db.postgres {
		lock = " FOR UPDATE OF o SKIP LOCKED"
	}
	var claim fulfillmentClaim
	err = tx.QueryRowContext(ctx, jobs.db.bind(`
		SELECT o.id, o.repository_id, q.address FROM print_orders o
		JOIN fulfillment_queue q ON q.order_id = o.id
		WHERE o.lulu_status = 'awaiting_payment' AND o.paid_at IS NOT NULL
		  AND o.lulu_package = ? AND (? = '' OR o.repository_id = ?)
		ORDER BY o.paid_at, o.id LIMIT 1`+lock), packageID, c.snapshot, c.snapshot).
		Scan(&claim.orderID, &claim.snapshot, &claim.address)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fulfillmentClaim{}, err
	}
	if err == nil {
		if _, err := tx.ExecContext(ctx, jobs.db.bind(`UPDATE print_orders SET lulu_status = 'submitting' WHERE id = ?`), claim.orderID); err != nil {
			return fulfillmentClaim{}, err
		}
		if _, err := tx.ExecContext(ctx, jobs.db.bind(`UPDATE fulfillment_queue SET claim_until = unixepoch() + ? WHERE order_id = ?`), int64(fulfillmentLease/time.Second), claim.orderID); err != nil {
			return fulfillmentClaim{}, err
		}
	}
	return claim, tx.Commit()
}

func (jobs *repositoryJobs) fulfillNext(ctx context.Context) error {
	claim, err := jobs.claimFulfillment(ctx)
	if err != nil || claim.orderID == "" {
		return err
	}
	work, cancel := context.WithTimeout(ctx, fulfillmentTimeout)
	defer cancel()
	var address luluAddress
	err = json.Unmarshal([]byte(claim.address), &address)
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
		jobID, err = jobs.checkout.lulu.submit(work, claim.orderID, items, address)
	}
	save, cancelSave := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelSave()
	if err != nil {
		log.Printf("Lulu sandbox order %s needs review: %v", claim.orderID, err)
		_, saveErr := jobs.db.ExecContext(save, `UPDATE print_orders SET lulu_status = 'needs_review' WHERE id = ? AND lulu_status = 'submitting'`, claim.orderID)
		return saveErr
	}
	return jobs.saveLuluJob(save, claim.orderID, jobID, "CREATED")
}

func (jobs *repositoryJobs) saveLuluJob(ctx context.Context, orderID string, jobID int64, status string) error {
	tx, err := jobs.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, jobs.db.bind(`
		UPDATE print_orders SET lulu_status = 'submitted', lulu_job_id = ?,
			lulu_vendor_status = ?, lulu_refresh_at = unixepoch() + 60
		WHERE id = ? AND lulu_status IN ('submitting', 'needs_review', 'submitted')`), jobID, status, orderID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, jobs.db.bind(`DELETE FROM fulfillment_queue WHERE order_id = ?`), orderID); err != nil {
		return err
	}
	return tx.Commit()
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
	Status     struct {
		Name string `json:"name"`
	} `json:"status"`
}

func (c *luluConfig) lookupJob(ctx context.Context, orderID string, id int64) (luluJobStatus, error) {
	var job luluJobStatus
	token, err := c.accessToken(ctx)
	if err != nil {
		return job, err
	}
	endpoint := luluSandbox + "/print-jobs/"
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
	var orderID string
	var jobID int64
	err := jobs.db.QueryRowContext(ctx, `
		UPDATE print_orders SET lulu_refresh_at = unixepoch() + 60
		WHERE id = (
			SELECT id FROM print_orders WHERE lulu_status = 'submitted'
			AND lulu_job_id IS NOT NULL AND lulu_refresh_at <= unixepoch()
			AND lulu_vendor_status NOT IN ('SHIPPED', 'CANCELED', 'REJECTED')
			ORDER BY lulu_refresh_at, id LIMIT 1
		) AND lulu_refresh_at <= unixepoch()
		RETURNING id, lulu_job_id`).Scan(&orderID, &jobID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	job, err := jobs.checkout.lulu.lookupJob(ctx, orderID, jobID)
	if err != nil {
		return fmt.Errorf("order %s: %w", orderID, err)
	}
	return jobs.saveLuluJob(ctx, orderID, job.ID, job.Status.Name)
}
