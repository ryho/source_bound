package main

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"github.com/signintech/gopdf"
)

//go:embed assets/nga-index.json.gz
var ngaCatalogData []byte

type coverArtwork struct {
	ID            string `json:"id"`
	Image         string `json:"image"`
	Title         string `json:"title"`
	Artist        string `json:"artist"`
	Date          string `json:"date"`
	Accession     string `json:"accession"`
	jpeg          []byte
	width, height int
}

var ngaCatalog = sync.OnceValues(func() ([]coverArtwork, error) {
	reader, err := gzip.NewReader(bytes.NewReader(ngaCatalogData))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	var catalog []coverArtwork
	err = json.NewDecoder(reader).Decode(&catalog)
	if err == nil && len(catalog) == 0 {
		err = errors.New("empty cover artwork catalog")
	}
	return catalog, err
})

func (art *coverArtwork) sourceURL() string {
	return "https://www.nga.gov/artworks/" + art.ID
}

// Each run shuffles the bundled catalog once, avoiding repeats between volumes.
// Only image downloads happen at runtime; the full catalog is never fetched.
func randomCoverArtworkLoader() func(context.Context) (*coverArtwork, error) {
	var order []int
	next := 0
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 3 || r.URL.Scheme != "https" || r.URL.Host != "api.nga.gov" || r.URL.User != nil {
			return errors.New("unexpected artwork image redirect")
		}
		return nil
	}}
	return func(ctx context.Context) (*coverArtwork, error) {
		catalog, err := ngaCatalog()
		if err != nil {
			return nil, fmt.Errorf("load cover artwork catalog: %w", err)
		}
		if order == nil {
			order = rand.Perm(len(catalog))
		}
		work, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		for attempt := 0; attempt < 3 && next < len(order); attempt++ {
			art := catalog[order[next]]
			next++
			if err := fetchCoverArtwork(work, client, &art); err == nil {
				return &art, nil
			}
			if work.Err() != nil {
				break
			}
		}
		return nil, errors.New("could not download cover artwork from the National Gallery of Art; try generating the PDFs again")
	}
}

func fetchCoverArtwork(ctx context.Context, client *http.Client, art *coverArtwork) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://api.nga.gov/iiif/"+art.Image+"/full/!1800,1200/0/default.jpg", nil)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", "Source Bound/1.0 (Index of American Design book covers)")
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("artwork image HTTP %d", response.StatusCode)
	}
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit {
		return errors.New("artwork image exceeds size limit")
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return err
	}
	if config.Width <= 0 || config.Height <= 0 || config.Width > 1800 || config.Height > 1200 {
		return errors.New("artwork image exceeds dimension limit")
	}
	art.jpeg, art.width, art.height = data, config.Width, config.Height
	return nil
}

// Fit the complete image inside the box without cropping or distorting it.
func drawCoverArtwork(pdf *gopdf.GoPdf, art *coverArtwork, x, y, width, height float64) error {
	if art == nil {
		return nil
	}
	if art.width <= 0 || art.height <= 0 {
		return errors.New("invalid cover artwork dimensions")
	}
	holder, err := gopdf.ImageHolderByBytes(art.jpeg)
	if err != nil {
		return err
	}
	scale := math.Min(width/float64(art.width), height/float64(art.height))
	w, h := float64(art.width)*scale, float64(art.height)*scale
	return pdf.ImageByHolder(holder, x+(width-w)/2, y+(height-h)/2, &gopdf.Rect{W: w, H: h})
}
