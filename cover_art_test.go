package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type artworkTransport func(*http.Request) (*http.Response, error)

func (f artworkTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCoverArtworkCatalog(t *testing.T) {
	catalog, err := ngaCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog) < 1000 {
		t.Fatalf("unexpectedly small catalog: %d", len(catalog))
	}
	seen := map[string]bool{}
	for _, art := range catalog {
		if seen[art.ID] || art.Title == "" || art.Image == "" || art.Accession == "" {
			t.Fatalf("invalid or duplicated artwork %q", art.ID)
		}
		seen[art.ID] = true
	}
}

func testArtworkJPEG(t *testing.T) []byte {
	t.Helper()
	if path := os.Getenv("SOURCEBOUND_COVER_TEST_IMAGE"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	picture := image.NewRGBA(image.Rect(0, 0, 160, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 160; x++ {
			picture.Set(x, y, color.RGBA{uint8(x), uint8(y), 80, 255})
		}
	}
	var buffer bytes.Buffer
	if err := jpeg.Encode(&buffer, picture, nil); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestCoverArtworkFetchValidation(t *testing.T) {
	jpegData := testArtworkJPEG(t)
	for _, tc := range []struct {
		name   string
		status int
		data   []byte
		valid  bool
	}{
		{"valid", 200, jpegData, true}, {"unavailable", 503, nil, false},
		{"not an image", 200, []byte("<html>error</html>"), false},
		{"oversized", 200, bytes.Repeat([]byte{'x'}, (8<<20)+1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: artworkTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "api.nga.gov" || !strings.HasSuffix(r.URL.Path, "/full/!1800,1200/0/default.jpg") {
					t.Fatalf("unexpected image URL: %s", r.URL)
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(bytes.NewReader(tc.data)), Header: make(http.Header)}, nil
			})}
			art := coverArtwork{Image: "fixture"}
			err := fetchCoverArtwork(context.Background(), client, &art)
			if (err == nil) != tc.valid {
				t.Fatalf("fetch error: %v", err)
			}
		})
	}
}

func TestCoverArtworkInAllVolumePDFs(t *testing.T) {
	catalog, err := ngaCatalog()
	if err != nil {
		t.Fatal(err)
	}
	var art coverArtwork
	for _, candidate := range catalog {
		if candidate.ID == "20222" {
			art = candidate
			break
		}
	}
	if art.ID == "" {
		t.Fatal("preview artwork missing")
	}
	art.jpeg = testArtworkJPEG(t)
	config, err := jpeg.DecodeConfig(bytes.NewReader(art.jpeg))
	if err != nil {
		t.Fatal(err)
	}
	art.width, art.height = config.Width, config.Height
	calls := 0
	edition := repositoryEdition{repository: "ytdl-org/youtube-dl", branch: "master", sha: strings.Repeat("a", 40), committed: time.Date(2026, 12, 13, 20, 32, 0, 0, time.UTC), loadArtwork: func(context.Context) (*coverArtwork, error) { calls++; return &art, nil }}
	volumes, err := renderRepositoryVolumes(context.Background(), []sourceFile{{"README.md", []byte("# Example source\n")}}, &edition, repositoryNoticeIndex{root: []string{"Example license notice"}})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(volumes) != 1 {
		t.Fatalf("loaded %d artworks for %d volumes", calls, len(volumes))
	}
	dir := t.TempDir()
	if output := os.Getenv("SOURCEBOUND_COVER_PREVIEW_DIR"); output != "" {
		dir = output
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range map[string][]byte{"interior": volumes[0].printInterior, "cover": volumes[0].printCover} {
		if !bytes.Contains(data, art.jpeg) {
			t.Fatalf("%s does not embed the selected image", name)
		}
		if !bytes.Contains(data, []byte(art.sourceURL())) {
			t.Fatalf("%s missing artwork source link", name)
		}
		path := filepath.Join(dir, name+".pdf")
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if tool, err := exec.LookPath("pdftotext"); err == nil {
			text, err := exec.Command(tool, path, "-").Output()
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(text, []byte("Carousel Horse")) || !bytes.Contains(text, []byte("Index of American Design")) {
				t.Fatalf("%s missing artwork credits", name)
			}
		}
	}
	failed := errors.New("artwork unavailable")
	edition.loadArtwork = func(context.Context) (*coverArtwork, error) { return nil, failed }
	if _, err := renderRepositoryVolumes(context.Background(), []sourceFile{{"README.md", []byte("example")}}, &edition, repositoryNoticeIndex{}); !errors.Is(err, failed) {
		t.Fatalf("artwork failure lost: %v", err)
	}
}

// Opt-in smoke check against the real IIIF service; normal tests stay offline.
func TestLiveNGACoverArtwork(t *testing.T) {
	if os.Getenv("SOURCEBOUND_NGA_LIVE_TEST") != "1" {
		t.Skip("set SOURCEBOUND_NGA_LIVE_TEST=1 to check the Gallery image service")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	load := randomCoverArtworkLoader()
	first, err := load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID || len(first.jpeg) == 0 || len(second.jpeg) == 0 {
		t.Fatal("expected distinct downloaded artwork for successive volumes")
	}
	t.Logf("Downloaded distinct NGA artworks %s and %s", first.ID, second.ID)
}
