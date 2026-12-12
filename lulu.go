package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const luluSandbox = "https://api.sandbox.lulu.com"

type luluConfig struct {
	key, secret, snapshot, interiorURL, coverURL, packageID string
	client                                                  *http.Client
}

func loadLulu(client *http.Client) (*luluConfig, error) {
	c := &luluConfig{
		key:         os.Getenv("LULU_CLIENT_KEY"),
		secret:      os.Getenv("LULU_CLIENT_SECRET"),
		snapshot:    os.Getenv("SOURCEBOUND_LULU_SNAPSHOT_ID"),
		interiorURL: os.Getenv("SOURCEBOUND_LULU_INTERIOR_URL"),
		coverURL:    os.Getenv("SOURCEBOUND_LULU_COVER_URL"),
		packageID:   os.Getenv("SOURCEBOUND_LULU_POD_PACKAGE_ID"),
		client:      client,
	}
	if c.key == "" && c.secret == "" && c.snapshot == "" && c.interiorURL == "" && c.coverURL == "" && c.packageID == "" {
		return nil, nil
	}
	if c.key == "" || c.secret == "" || c.snapshot == "" || c.packageID == "" {
		return nil, errors.New("Lulu sandbox requires client credentials, a snapshot ID, and a POD package ID")
	}
	for _, asset := range []string{c.interiorURL, c.coverURL} {
		u, err := url.Parse(asset)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return nil, errors.New("Lulu sandbox requires HTTPS interior and cover PDF URLs")
		}
	}
	return c, nil
}

type stripeShipping struct {
	Name    string `json:"name"`
	Address struct {
		Line1      string `json:"line1"`
		Line2      string `json:"line2"`
		City       string `json:"city"`
		State      string `json:"state"`
		Country    string `json:"country"`
		PostalCode string `json:"postal_code"`
	} `json:"address"`
}

type luluAddress struct {
	Name     string `json:"name"`
	Street1  string `json:"street1"`
	Street2  string `json:"street2,omitempty"`
	City     string `json:"city"`
	State    string `json:"state_code"`
	Country  string `json:"country_code"`
	Postcode string `json:"postcode"`
	Phone    string `json:"phone_number"`
	Email    string `json:"email"`
}

type luluPDF struct {
	URL string `json:"source_url"`
	MD5 string `json:"source_md5_sum,omitempty"`
}

type luluLineItem struct {
	ExternalID string `json:"external_id"`
	Title      string `json:"title"`
	Quantity   int    `json:"quantity"`
	Printable  struct {
		Interior  luluPDF `json:"interior"`
		Cover     luluPDF `json:"cover"`
		PackageID string  `json:"pod_package_id"`
	} `json:"printable_normalization"`
}

type luluPrintJob struct {
	ExternalID      string         `json:"external_id"`
	ContactEmail    string         `json:"contact_email"`
	ShippingLevel   string         `json:"shipping_level"`
	ShippingAddress luluAddress    `json:"shipping_address"`
	LineItems       []luluLineItem `json:"line_items"`
}

func (c *luluConfig) submit(ctx context.Context, orderID, repository string, pdf []byte, address luluAddress) (int64, error) {
	if len(pdf) == 0 || address.Country != "US" || address.Name == "" || address.Street1 == "" ||
		address.City == "" || address.State == "" || address.Postcode == "" || address.Phone == "" || address.Email == "" {
		return 0, errors.New("missing snapshot PDF or required US shipping/contact fields")
	}

	tokenRequest, err := http.NewRequestWithContext(ctx, http.MethodPost,
		luluSandbox+"/auth/realms/glasstree/protocol/openid-connect/token", strings.NewReader("grant_type=client_credentials"))
	if err != nil {
		return 0, err
	}
	tokenRequest.SetBasicAuth(c.key, c.secret)
	tokenRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var token struct {
		AccessToken string `json:"access_token"`
	}
	if err := c.request(tokenRequest, http.StatusOK, &token); err != nil {
		return 0, fmt.Errorf("Lulu authentication: %w", err)
	}
	if token.AccessToken == "" {
		return 0, errors.New("Lulu response did not contain an access token")
	}

	item := luluLineItem{ExternalID: c.snapshot, Title: repository, Quantity: 1}
	// Lulu uses this checksum to validate that it fetched the saved snapshot bytes.
	item.Printable.Interior = luluPDF{URL: c.interiorURL, MD5: fmt.Sprintf("%x", md5.Sum(pdf))}
	item.Printable.Cover = luluPDF{URL: c.coverURL}
	item.Printable.PackageID = c.packageID
	payload, err := json.Marshal(luluPrintJob{
		ExternalID: orderID, ContactEmail: address.Email, ShippingLevel: "MAIL",
		ShippingAddress: address, LineItems: []luluLineItem{item},
	})
	if err != nil {
		return 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, luluSandbox+"/print-jobs/", bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+token.AccessToken)
	request.Header.Set("Content-Type", "application/json")
	var job struct {
		ID int64 `json:"id"`
	}
	if err := c.request(request, http.StatusCreated, &job); err != nil {
		return 0, fmt.Errorf("Lulu print job: %w", err)
	}
	if job.ID <= 0 {
		return 0, errors.New("Lulu response did not contain a print job ID")
	}
	return job.ID, nil
}

func (c *luluConfig) request(r *http.Request, status int, result any) error {
	resp, err := c.client.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != status {
		return fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(result); err != nil {
		return errors.New("invalid Lulu response")
	}
	return nil
}

func (jobs *repositoryJobs) fulfillLulu(ctx context.Context, orderID, sessionID string, subtotal int64, address luluAddress) error {
	c := jobs.checkout.lulu
	// Commit the claim before any network I/O. An interrupted submission stays
	// claimed because Lulu may have accepted it before the response was lost.
	result, err := jobs.db.ExecContext(ctx, `
		UPDATE print_orders SET lulu_status = 'submitting'
		WHERE id = ? AND repository_id = ? AND stripe_session_id = ? AND amount_cents = ?
		  AND paid_at IS NOT NULL AND lulu_status = 'awaiting_payment'`, orderID, c.snapshot, sessionID, subtotal)
	if err != nil {
		return err
	}
	claimed, err := result.RowsAffected()
	if err != nil || claimed == 0 {
		return err
	}

	work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
	defer cancel()
	repository, pdf, err := jobs.pdf(work, c.snapshot)
	var jobID int64
	if err == nil {
		jobID, err = c.submit(work, orderID, repository, pdf, address)
	}
	status := "submitted"
	var savedID sql.NullInt64
	if err == nil {
		savedID = sql.NullInt64{Int64: jobID, Valid: true}
	} else {
		status = "needs_review"
		log.Printf("Lulu sandbox order %s needs review: %v", orderID, err)
	}
	save, cancelSave := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelSave()
	_, err = jobs.db.ExecContext(save, `UPDATE print_orders SET lulu_status = ?, lulu_job_id = ? WHERE id = ?`, status, savedID, orderID)
	return err
}
