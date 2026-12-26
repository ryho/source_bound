package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

const luluLive = "https://api.lulu.com"
const luluSandbox = "https://api.sandbox.lulu.com"
const luluShippingLevel = "MAIL"

type luluConfig struct {
	live                   bool
	key, secret, packageID string
	client                 *http.Client
	artifactOrigin         string
	s3Artifacts            bool
}

type luluVolumeFiles struct {
	InteriorURL string `json:"interior_url"`
	CoverURL    string `json:"cover_url"`
}

func loadLulu(client *http.Client) (*luluConfig, error) {
	return loadLuluSettings(client, os.Getenv)
}

func loadLuluSettings(client *http.Client, setting func(string) string) (*luluConfig, error) {
	mode, err := paymentMode(setting)
	if err != nil {
		return nil, err
	}
	c := &luluConfig{
		live:           mode == "live",
		key:            setting("LULU_CLIENT_KEY"),
		secret:         setting("LULU_CLIENT_SECRET"),
		client:         client,
		artifactOrigin: strings.TrimSuffix(setting("SOURCEBOUND_LULU_ARTIFACT_ORIGIN"), "/"),
	}
	if c.artifactOrigin == "" && c.key == "" && c.secret == "" {
		return nil, nil
	}
	c.s3Artifacts = setting("SOURCEBOUND_S3_BUCKET") != ""
	if c.artifactOrigin != "" {
		origin, err := url.Parse(c.artifactOrigin)
		if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil ||
			origin.Path != "" || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" {
			return nil, errors.New("SOURCEBOUND_LULU_ARTIFACT_ORIGIN requires a public HTTPS origin")
		}
	}
	if c.key == "" || c.secret == "" || !c.generatedFiles() {
		return nil, errors.New("Lulu requires API credentials and S3 storage or a public HTTPS artifact origin")
	}
	c.packageID = paperbackPackage
	return c, nil
}

func (c *luluConfig) apiOrigin() string {
	if c.live {
		return luluLive
	}
	return luluSandbox
}

func (c *luluConfig) generatedFiles() bool {
	return c.artifactOrigin != "" || c.s3Artifacts
}

func (c *luluConfig) supports(job repositoryJob) bool {
	return c.generatedFiles() && (job.artifactPrefix != "" || c.artifactOrigin != "") && job.printFileCount > 0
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

func (c *luluConfig) submit(ctx context.Context, orderID string, items []luluLineItem, address luluAddress, levels ...string) (int64, error) {
	if len(items) == 0 || !address.complete() {
		return 0, errors.New("missing snapshot PDF or required US shipping/contact fields")
	}

	token, err := c.accessToken(ctx)
	if err != nil {
		return 0, err
	}

	level := luluShippingLevel
	if len(levels) > 0 && levels[0] != "" {
		level = levels[0]
	}
	payload, err := json.Marshal(luluPrintJob{
		ExternalID: orderID, ContactEmail: address.Email, ShippingLevel: level,
		ShippingAddress: address, LineItems: items,
	})
	if err != nil {
		return 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiOrigin()+"/print-jobs/", bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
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

func (c *luluConfig) accessToken(ctx context.Context) (string, error) {
	tokenRequest, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.apiOrigin()+"/auth/realms/glasstree/protocol/openid-connect/token", strings.NewReader("grant_type=client_credentials"))
	if err != nil {
		return "", err
	}
	tokenRequest.SetBasicAuth(c.key, c.secret)
	tokenRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var token struct {
		AccessToken string `json:"access_token"`
	}
	if err := c.request(tokenRequest, http.StatusOK, &token); err != nil {
		return "", fmt.Errorf("Lulu authentication: %w", err)
	}
	if token.AccessToken == "" {
		return "", errors.New("Lulu response did not contain an access token")
	}
	return token.AccessToken, nil

}

type luluHTTPError int

func (status luluHTTPError) Error() string {
	return fmt.Sprintf("unexpected HTTP status %d", int(status))
}

var errInvalidLuluResponse = errors.New("invalid Lulu response")

func (c *luluConfig) request(r *http.Request, status int, result any) error {
	resp, err := c.client.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != status {
		return luluHTTPError(resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(result); err != nil {
		return errInvalidLuluResponse
	}
	return nil
}

func (jobs *repositoryJobs) luluOrderItems(ctx context.Context, orderID, snapshot string) ([]luluLineItem, error) {
	c := jobs.checkout.lulu
	order, err := jobs.store.get(ctx, "order", orderID)
	if err != nil {
		return nil, err
	}
	volumes := order.Volumes
	if !supportedPrintPackage(order.Package) {
		return nil, errors.New("Unsupported saved print option")
	}
	selected := *c
	selected.packageID = order.Package
	c = &selected
	if len(volumes) == 0 {
		volumes = []int{1}
	}
	snapshotRecord, err := jobs.store.get(ctx, "snapshot", snapshot)
	if err != nil {
		return nil, err
	}
	prefix := snapshotRecord.Prefix
	items := make([]luluLineItem, 0, len(volumes))
	for _, number := range volumes {
		repository, pdf, err := jobs.repositoryPrintFile(ctx, snapshot, number, false)
		if err != nil {
			return nil, err
		}
		if err := jobs.prepareHardcover(ctx, snapshotRecord, number, order.Package); err != nil {
			return nil, err
		}
		files, err := jobs.luluGeneratedFileURLs(ctx, snapshot, prefix, number, order.Package)
		if err != nil {
			return nil, err
		}
		item := c.lineItem(fmt.Sprintf("%s-%d", snapshot, number), fmt.Sprintf("%s · Volume %d", repository, number), files, pdf)
		item.Quantity = max(1, order.Copies)
		items = append(items, item)
	}
	return items, nil
}

func (c *luluConfig) lineItem(id, title string, files luluVolumeFiles, pdf []byte) luluLineItem {
	item := luluLineItem{ExternalID: id, Title: title, Quantity: 1}
	item.Printable.Interior = luluPDF{URL: files.InteriorURL, MD5: fmt.Sprintf("%x", md5.Sum(pdf))}
	item.Printable.Cover = luluPDF{URL: files.CoverURL}
	item.Printable.PackageID = c.packageID
	return item
}

func (jobs *repositoryJobs) luluGeneratedFileURLs(ctx context.Context, snapshot, prefix string, number int, skus ...string) (luluVolumeFiles, error) {
	var files luluVolumeFiles
	coverName := "cover"
	if len(skus) > 0 && hardcoverPackage(skus[0]) {
		coverName = hardcoverCoverName
	}
	if prefix == "" || (!jobs.checkout.lulu.s3Artifacts && jobs.checkout.lulu.artifactOrigin != "") {
		origin := jobs.checkout.lulu.artifactOrigin
		if origin == "" {
			return files, errors.New("no public origin configured for the saved print files")
		}
		base := origin + printFilePath(snapshot, number)
		return luluVolumeFiles{InteriorURL: base + "/interior.pdf", CoverURL: base + "/" + coverName + ".pdf"}, nil
	}
	if jobs.artifacts == nil {
		return files, errors.New("S3 storage must be configured to fulfill this order")
	}
	var err error
	files.InteriorURL, err = jobs.artifacts.downloadURL(ctx, artifactKey(prefix, number, "interior"))
	if err != nil {
		return files, err
	}
	files.CoverURL, err = jobs.artifacts.downloadURL(ctx, artifactKey(prefix, number, coverName))
	return files, err
}
