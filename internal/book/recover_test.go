package book_test

import (
	"image"
	"image/draw"
	"testing"

	bookpkg "sourcebound/internal/book"
)

func TestScanBounds(t *testing.T) {
	bed := image.Rect(10, 20, 500, 650)
	sheet := image.Rect(32, 60, 457, 610)
	for _, tc := range []struct {
		name        string
		paper, want image.Rectangle
	}{
		{"off center", sheet, sheet},
		{"full frame", bed, bed},
		{"partial border", sheet.Add(image.Pt(-22, 0)), bed},
		{"wrong proportions", image.Rect(32, 60, 457, 575), bed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scan := image.NewGray(bed)
			draw.Draw(scan, tc.paper, image.White, image.Point{}, draw.Src)
			// Isolated bright marks on the bed should not change the detected edge.
			draw.Draw(scan, image.Rect(12, 330, 17, 340), image.White, image.Point{}, draw.Src)
			if got := bookpkg.ScanBounds(scan); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
