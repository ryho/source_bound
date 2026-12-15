package main

import (
	"bytes"
	"image/jpeg"
	"io"
	"testing"

	"github.com/signintech/gopdf"
)

func TestHardcoverCoverRetainsPDFPanels(t *testing.T) {
	art := &coverArtwork{ID: "20222", Title: "Test artwork", Artist: "Test artist", jpeg: testArtworkJPEG(t)}
	config, err := jpeg.DecodeConfig(bytes.NewReader(art.jpeg))
	if err != nil {
		t.Fatal(err)
	}
	art.width, art.height = config.Width, config.Height
	for _, pages := range []int{32, 340, 748, 800} {
		source, err := renderPaperbackCover(repositoryEdition{repository: "test/example", sha: "0123456789", artwork: art}, 1, 1, pages)
		if err != nil {
			t.Fatal(err)
		}
		size := gopdf.Rect{W: 1490, H: 918}
		cover, err := renderHardcoverCover(source, pages, size, "test/example", 1)
		if err != nil {
			t.Fatalf("%d pages: %v", pages, err)
		}
		var pdf gopdf.GoPdf
		pdf.Start(gopdf.Config{})
		var stream io.ReadSeeker = bytes.NewReader(cover)
		boxes := pdf.GetStreamPageSizes(&stream)
		if len(boxes) != 1 || boxes[1]["/MediaBox"]["w"] != size.W || boxes[1]["/MediaBox"]["h"] != size.H {
			t.Fatalf("incorrect hardcover size: %+v", boxes)
		}
		if _, err := renderHardcoverCover(source, pages+100, size, "test/example", 1); err == nil {
			t.Fatal("mismatched paperback accepted")
		}
	}
	if _, err := renderHardcoverCover([]byte("not a PDF"), 32, gopdf.Rect{W: 1490, H: 918}, "test/example", 1); err == nil {
		t.Fatal("invalid PDF accepted")
	}
}

func TestPrintCatalogueIsStandardBWOnly(t *testing.T) {
	if len(printOptions) != 4 {
		t.Fatal("expected four print choices")
	}
	for _, id := range []string{"standard-matte", "standard-gloss", "hardcover-matte", "hardcover-gloss"} {
		if _, err := selectedPrintOption(id); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"premium-matte", "color-gloss"} {
		if _, err := selectedPrintOption(id); err == nil {
			t.Fatal("removed print choice still offered")
		}
	}
}
