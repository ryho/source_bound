package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"

	"github.com/signintech/gopdf"
)

const hardcoverCoverName = "cover-hardcover-v1"

// Retain the existing artwork and typography as vector PDF panels. Only the
// back/front panels are reused: the paperback spine and bleed are discarded.
// Lulu supplies the complete casewrap size, including its wrap and spine.
func renderHardcoverCover(source []byte, pages int, size gopdf.Rect, repository string, number int) ([]byte, error) {
	return wrapHardcover(source, pages, size, repository, number, 1, "")
}

func wrapHardcover(source []byte, pages int, size gopdf.Rect, repository string, number, total int, color string) (data []byte, err error) {
	defer func() {
		if p := recover(); p != nil {
			data = nil
			err = fmt.Errorf("import paperback cover: %v", p)
		}
	}()
	const wrap = 54.0 // Lulu casewrap: 0.75-inch outer wrap on every edge.
	if size.W < 2*pageWidth+2*wrap || size.W > 1800 || math.Abs(size.H-(pageHeight+2*wrap)) > 36 {
		return nil, errors.New("Unexpected Lulu hardcover cover dimensions")
	}
	var pdf gopdf.GoPdf
	pdf.Start(gopdf.Config{PageSize: size})
	pdf.AddPage()
	var stream io.ReadSeeker = bytes.NewReader(source)
	boxes := pdf.GetStreamPageSizes(&stream)
	box := boxes[1]["/MediaBox"]
	expected := paperbackCoverSize(pages)
	if len(boxes) != 1 || math.Abs(box["w"]-expected.W) > 1 || math.Abs(box["h"]-expected.H) > 1 {
		return nil, errors.New("Saved paperback cover does not match this volume")
	}
	template := pdf.ImportPageStream(&stream, 1, "/MediaBox")
	top := (size.H - pageHeight) / 2
	front := size.W - top - pageWidth
	// Older snapshots have no cover color and need their original cream wrap.
	if color == "" {
		pdf.SetFillColor(235, 234, 222)
	} else {
		pdf.SetFillColor(coverColors[color].channels())
	}
	pdf.RectFromUpperLeftWithStyle(0, 0, size.W, size.H, "F")
	for _, panel := range []struct{ target, source float64 }{{top, paperbackBleed}, {front, expected.W - paperbackBleed - pageWidth}} {
		x := panel.target
		pdf.SaveGraphicsState()
		pdf.ClipPolygon([]gopdf.Point{{X: x, Y: top}, {X: x + pageWidth, Y: top}, {X: x + pageWidth, Y: top + pageHeight}, {X: x, Y: top + pageHeight}})
		pdf.UseImportedTemplate(template, x-panel.source, top-paperbackBleed, expected.W, expected.H)
		pdf.RestoreGraphicsState()
	}
	// The 0.125-inch board overhang on the outer edge of each panel
	// consumes part of the space between the imported Letter panels.
	spineWidth := front - top - pageWidth - 2*9
	if color != "" {
		if err := pdf.AddTTFFontData("Library", librarySerif); err != nil {
			return nil, err
		}
		b := binding{p: &pdf}
		b.spine(size, spineWidth, pages, repository, number, total)
		if b.err != nil {
			return nil, b.err
		}
	} else if err := drawCoverSpine(&pdf, repository, number, pages, size, spineWidth); err != nil {
		return nil, err
	}
	return pdf.GetBytesPdfReturnErr()
}

func (c *luluConfig) hardcoverDimensions(ctx context.Context, sku string, pages int) (gopdf.Rect, error) {
	token, err := c.accessToken(ctx)
	if err != nil {
		return gopdf.Rect{}, err
	}
	payload, _ := json.Marshal(map[string]any{"pod_package_id": sku, "interior_page_count": pages, "unit": "pt"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiOrigin()+"/cover-dimensions/", bytes.NewReader(payload))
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

func (jobs *repositoryJobs) prepareHardcover(ctx context.Context, snapshot storedRecord, number int, sku string) error {
	if !hardcoverPackage(sku) {
		return nil
	}
	if snapshot.Prefix == "" || jobs.artifacts == nil || number < 1 || number > len(snapshot.PrintPages) {
		return errors.New("Saved print files are required for hardcover")
	}
	size, err := jobs.checkout.lulu.hardcoverDimensions(ctx, sku, snapshot.PrintPages[number-1])
	if err != nil {
		return err
	}
	source, err := jobs.artifacts.get(ctx, artifactKey(snapshot.Prefix, number, "cover"))
	if err != nil {
		return err
	}
	cover, err := wrapHardcover(source, snapshot.PrintPages[number-1], size, snapshot.Repository, number, len(snapshot.PrintPages), snapshot.Options.CoverColor)
	if err != nil {
		return err
	}
	return jobs.artifacts.put(ctx, artifactKey(snapshot.Prefix, number, hardcoverCoverName), cover)
}
