package fulfillment

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"

	"github.com/signintech/gopdf"

	coverpkg "sourcebound/internal/cover"
	printingpkg "sourcebound/internal/printing"
	storepkg "sourcebound/internal/store"
)

func (c *LuluConfig) hardcoverDimensions(ctx context.Context, sku string, pages int) (gopdf.Rect, error) {
	token, err := c.AccessToken(ctx)
	if err != nil {
		return gopdf.Rect{}, err
	}
	payload, _ := json.Marshal(map[string]any{"pod_package_id": sku, "interior_page_count": pages, "unit": "pt"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.ApiOrigin()+"/cover-dimensions/", bytes.NewReader(payload))
	if err != nil {
		return gopdf.Rect{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	var result struct {
		Width  string `json:"width"`
		Height string `json:"height"`
		Unit   string `json:"unit"`
	}
	if err = c.request(req, http.StatusCreated, &result); err != nil {
		return gopdf.Rect{}, err
	}
	w, e1 := strconv.ParseFloat(result.Width, 64)
	h, e2 := strconv.ParseFloat(result.Height, 64)
	if result.Unit != "pt" || e1 != nil || e2 != nil || math.IsNaN(w) || math.IsNaN(h) || math.IsInf(w, 0) || math.IsInf(h, 0) {
		return gopdf.Rect{}, errors.New("Invalid hardcover dimensions")
	}
	return gopdf.Rect{W: w, H: h}, nil
}

func (jobs *Service) PrepareHardcover(ctx context.Context, snapshot storepkg.StoredRecord, number int, sku string) error {
	if !printingpkg.HardcoverPackage(sku) {
		return nil
	}
	if snapshot.Prefix == "" || jobs.Artifacts == nil || number < 1 || number > len(snapshot.PrintPages) {
		return errors.New("Saved print files are required for hardcover")
	}
	size, err := jobs.Lulu.hardcoverDimensions(ctx, sku, snapshot.PrintPages[number-1])
	if err != nil {
		return err
	}
	source, err := jobs.Artifacts.Get(ctx, storepkg.ArtifactKey(snapshot.Prefix, number, "cover"))
	if err != nil {
		return err
	}
	cover, err := coverpkg.WrapHardcover(source, snapshot.PrintPages[number-1], size, snapshot.Repository, number, len(snapshot.PrintPages), snapshot.Options.CoverColor, snapshot.Options.BookTitle)
	if err != nil {
		return err
	}
	return jobs.Artifacts.Put(ctx, storepkg.ArtifactKey(snapshot.Prefix, number, coverpkg.HardcoverCoverName), cover)
}
