package fulfillment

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

	awspkg "sourcebound/internal/aws"
	coverpkg "sourcebound/internal/cover"
	printingpkg "sourcebound/internal/printing"
	snapshotpkg "sourcebound/internal/snapshot"
	storepkg "sourcebound/internal/store"
)

const LuluLive = "https://api.lulu.com"

const luluSandbox = "https://api.sandbox.lulu.com"

const luluShippingLevel = "MAIL"

type LuluConfig struct {
	live                   bool
	key, Secret, PackageID string
	Client                 *http.Client
	ArtifactOrigin         string
	S3Artifacts            bool
}

type luluVolumeFiles struct {
	InteriorURL string `json:"interior_url"`
	CoverURL    string `json:"cover_url"`
}

func loadLulu(client *http.Client) (*LuluConfig, error) {
	return LoadLuluSettings(client, os.Getenv)
}

func LoadLuluSettings(client *http.Client, setting func(string) string) (*LuluConfig, error) {
	mode, err := awspkg.PaymentMode(setting)
	if err != nil {
		return nil, err
	}
	c := &LuluConfig{
		live:           mode == "live",
		key:            setting("LULU_CLIENT_KEY"),
		Secret:         setting("LULU_CLIENT_SECRET"),
		Client:         client,
		ArtifactOrigin: strings.TrimSuffix(setting("SOURCEBOUND_LULU_ARTIFACT_ORIGIN"), "/"),
	}
	if c.ArtifactOrigin == "" && c.key == "" && c.Secret == "" {
		return nil, nil
	}
	c.S3Artifacts = setting("SOURCEBOUND_S3_BUCKET") != ""
	if c.ArtifactOrigin != "" {
		origin, err := url.Parse(c.ArtifactOrigin)
		if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil ||
			origin.Path != "" || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" {
			return nil, errors.New("SOURCEBOUND_LULU_ARTIFACT_ORIGIN requires a public HTTPS origin")
		}
	}
	if c.key == "" || c.Secret == "" || !c.GeneratedFiles() {
		return nil, errors.New("Lulu requires API credentials and S3 storage or a public HTTPS artifact origin")
	}
	c.PackageID = coverpkg.PaperbackPackage
	return c, nil
}

func (c *LuluConfig) ApiOrigin() string {
	if c.live {
		return LuluLive
	}
	return luluSandbox
}

func (c *LuluConfig) GeneratedFiles() bool {
	return c.ArtifactOrigin != "" || c.S3Artifacts
}

func (c *LuluConfig) Supports(job snapshotpkg.Job) bool {
	return c.GeneratedFiles() && (job.ArtifactPrefix != "" || c.ArtifactOrigin != "") && job.PrintFileCount > 0
}

type luluPDF struct {
	URL string `json:"source_url"`
	MD5 string `json:"source_md5_sum,omitempty"`
}

type LuluLineItem struct {
	ExternalID string `json:"external_id"`
	Title      string `json:"title"`
	Quantity   int    `json:"quantity"`
	Printable  struct {
		Interior  luluPDF `json:"interior"`
		Cover     luluPDF `json:"cover"`
		PackageID string  `json:"pod_package_id"`
	} `json:"printable_normalization"`
}

type LuluPrintJob struct {
	ExternalID      string                  `json:"external_id"`
	ContactEmail    string                  `json:"contact_email"`
	ShippingLevel   string                  `json:"shipping_level"`
	ShippingAddress printingpkg.LuluAddress `json:"shipping_address"`
	LineItems       []LuluLineItem          `json:"line_items"`
}

func (c *LuluConfig) Submit(ctx context.Context, orderID string, items []LuluLineItem, address printingpkg.LuluAddress, levels ...string) (int64, error) {
	if len(items) == 0 || !address.Complete() {
		return 0, errors.New("missing snapshot PDF or required US shipping/contact fields")
	}

	token, err := c.AccessToken(ctx)
	if err != nil {
		return 0, err
	}

	level := luluShippingLevel
	if len(levels) > 0 && levels[0] != "" {
		level = levels[0]
	}
	payload, err := json.Marshal(LuluPrintJob{
		ExternalID: orderID, ContactEmail: address.Email, ShippingLevel: level,
		ShippingAddress: address, LineItems: items,
	})
	if err != nil {
		return 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.ApiOrigin()+"/print-jobs/", bytes.NewReader(payload))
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

func (c *LuluConfig) AccessToken(ctx context.Context) (string, error) {
	tokenRequest, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.ApiOrigin()+"/auth/realms/glasstree/protocol/openid-connect/token", strings.NewReader("grant_type=client_credentials"))
	if err != nil {
		return "", err
	}
	tokenRequest.SetBasicAuth(c.key, c.Secret)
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

func (c *LuluConfig) request(r *http.Request, status int, result any) error {
	resp, err := c.Client.Do(r)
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

func (jobs *Service) luluOrderItems(ctx context.Context, orderID, snapshot string) ([]LuluLineItem, error) {
	c := jobs.Lulu
	order, err := jobs.Store.Get(ctx, "order", orderID)
	if err != nil {
		return nil, err
	}
	volumes := order.Volumes
	if !printingpkg.SupportedPrintPackage(order.Package) {
		return nil, errors.New("Unsupported saved print option")
	}
	selected := *c
	selected.PackageID = order.Package
	c = &selected
	if len(volumes) == 0 {
		volumes = []int{1}
	}
	snapshotRecord, err := jobs.Store.Get(ctx, "snapshot", snapshot)
	if err != nil {
		return nil, err
	}
	prefix := snapshotRecord.Prefix
	items := make([]LuluLineItem, 0, len(volumes))
	for _, number := range volumes {
		repository, pdf, err := jobs.snapshots().RepositoryPrintFile(ctx, snapshot, number, false)
		if err != nil {
			return nil, err
		}
		if err := jobs.PrepareHardcover(ctx, snapshotRecord, number, order.Package); err != nil {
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

func (c *LuluConfig) lineItem(id, title string, files luluVolumeFiles, pdf []byte) LuluLineItem {
	item := LuluLineItem{ExternalID: id, Title: title, Quantity: 1}
	item.Printable.Interior = luluPDF{URL: files.InteriorURL, MD5: fmt.Sprintf("%x", md5.Sum(pdf))}
	item.Printable.Cover = luluPDF{URL: files.CoverURL}
	item.Printable.PackageID = c.PackageID
	return item
}

func (jobs *Service) luluGeneratedFileURLs(ctx context.Context, snapshot, prefix string, number int, skus ...string) (luluVolumeFiles, error) {
	var files luluVolumeFiles
	coverName := "cover"
	if len(skus) > 0 && printingpkg.HardcoverPackage(skus[0]) {
		coverName = coverpkg.HardcoverCoverName
	}
	if prefix == "" || (!jobs.Lulu.S3Artifacts && jobs.Lulu.ArtifactOrigin != "") {
		origin := jobs.Lulu.ArtifactOrigin
		if origin == "" {
			return files, errors.New("no public origin configured for the saved print files")
		}
		base := origin + snapshotpkg.PrintFilePath(snapshot, number)
		return luluVolumeFiles{InteriorURL: base + "/interior.pdf", CoverURL: base + "/" + coverName + ".pdf"}, nil
	}
	if jobs.Artifacts == nil {
		return files, errors.New("S3 storage must be configured to fulfill this order")
	}
	var err error
	files.InteriorURL, err = jobs.Artifacts.DownloadURL(ctx, storepkg.ArtifactKey(prefix, number, "interior"))
	if err != nil {
		return files, err
	}
	files.CoverURL, err = jobs.Artifacts.DownloadURL(ctx, storepkg.ArtifactKey(prefix, number, coverName))
	return files, err
}
