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

const luluSandbox = "https://api.sandbox.lulu.com"
const luluShippingLevel = "MAIL"

type luluConfig struct {
	key, secret, snapshot, interiorURL, coverURL, packageID string
	client                                                  *http.Client
	volumeFiles                                             []luluVolumeFiles
	artifactOrigin                                          string
	s3Artifacts                                             bool
}

type luluVolumeFiles struct {
	InteriorURL string `json:"interior_url"`
	CoverURL    string `json:"cover_url"`
}

func loadLulu(client *http.Client) (*luluConfig, error) {
	return loadLuluSettings(client, os.Getenv)
}

func loadLuluSettings(client *http.Client, setting func(string) string) (*luluConfig, error) {
	c := &luluConfig{
		key:            setting("LULU_CLIENT_KEY"),
		secret:         setting("LULU_CLIENT_SECRET"),
		snapshot:       setting("SOURCEBOUND_LULU_SNAPSHOT_ID"),
		interiorURL:    setting("SOURCEBOUND_LULU_INTERIOR_URL"),
		coverURL:       setting("SOURCEBOUND_LULU_COVER_URL"),
		packageID:      setting("SOURCEBOUND_LULU_POD_PACKAGE_ID"),
		client:         client,
		artifactOrigin: strings.TrimSuffix(setting("SOURCEBOUND_LULU_ARTIFACT_ORIGIN"), "/"),
	}
	manifest := setting("SOURCEBOUND_LULU_VOLUME_FILES")
	if c.artifactOrigin == "" && manifest == "" && c.key == "" && c.secret == "" && c.snapshot == "" && c.interiorURL == "" && c.coverURL == "" && c.packageID == "" {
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
	if c.generatedFiles() {
		if c.key == "" || c.secret == "" || c.interiorURL != "" || c.coverURL != "" || manifest != "" ||
			(c.packageID != "" && c.packageID != paperbackPackage) {
			return nil, errors.New("generated Lulu files require sandbox credentials and use the Source Bound US Letter paperback package")
		}
		c.packageID = paperbackPackage
		return c, nil
	}
	if c.key == "" || c.secret == "" || c.snapshot == "" || c.packageID == "" {
		return nil, errors.New("Lulu sandbox requires client credentials, a snapshot ID, and a POD package ID")
	}
	files := []luluVolumeFiles{{InteriorURL: c.interiorURL, CoverURL: c.coverURL}}
	if manifest != "" {
		if c.interiorURL != "" || c.coverURL != "" {
			return nil, errors.New("configure either Lulu volume files or single-book PDF URLs")
		}
		if err := json.Unmarshal([]byte(manifest), &c.volumeFiles); err != nil || len(c.volumeFiles) < 2 {
			return nil, errors.New("SOURCEBOUND_LULU_VOLUME_FILES requires an ordered JSON array of at least two volume file pairs")
		}
		files = c.volumeFiles
	}
	for _, pair := range files {
		for _, asset := range []string{pair.InteriorURL, pair.CoverURL} {
			u, err := url.Parse(asset)
			if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
				return nil, errors.New("Lulu sandbox requires HTTPS interior and cover PDF URLs")
			}
		}
	}
	return c, nil
}

func (c *luluConfig) generatedFiles() bool {
	return c.artifactOrigin != "" || c.s3Artifacts
}

func (c *luluConfig) supports(job repositoryJob) bool {
	if c.generatedFiles() {
		if job.artifactPrefix == "" && c.artifactOrigin == "" {
			return false
		}
		return (c.snapshot == "" || c.snapshot == job.id) && job.printFileCount == max(1, len(job.volumePages))
	}
	return c.snapshot == job.id && len(c.volumeFiles) == len(job.volumePages)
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
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, luluSandbox+"/print-jobs/", bytes.NewReader(payload))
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
		luluSandbox+"/auth/realms/glasstree/protocol/openid-connect/token", strings.NewReader("grant_type=client_credentials"))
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

func (jobs *repositoryJobs) luluOrderItems(ctx context.Context, orderID, snapshot string) ([]luluLineItem, error) {
	c := jobs.checkout.lulu
	order, err := jobs.store.get(ctx, "order", orderID)
	if err != nil {
		return nil, err
	}
	volumes := order.Volumes
	if c.generatedFiles() {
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
	if len(volumes) == 0 {
		if len(c.volumeFiles) != 0 {
			return nil, errors.New("single-book Lulu files are no longer configured")
		}
		repository, pdf, err := jobs.pdf(ctx, c.snapshot)
		if err != nil {
			return nil, err
		}
		files := luluVolumeFiles{InteriorURL: c.interiorURL, CoverURL: c.coverURL}
		return []luluLineItem{c.lineItem(c.snapshot, repository, files, pdf)}, nil
	}
	items := make([]luluLineItem, 0, len(volumes))
	for _, number := range volumes {
		if number < 1 || number > len(c.volumeFiles) {
			return nil, fmt.Errorf("Lulu files unavailable for volume %d", number)
		}
		repository, pdf, err := jobs.volumePDF(ctx, c.snapshot, number)
		if err != nil {
			return nil, err
		}
		items = append(items, c.lineItem(fmt.Sprintf("%s-%d", c.snapshot, number),
			fmt.Sprintf("%s · Volume %d", repository, number), c.volumeFiles[number-1], pdf))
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
