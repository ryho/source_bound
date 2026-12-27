package cover

import (
	"bytes"
	"io"
	"testing"

	"github.com/signintech/gopdf"

	sourcepkg "sourcebound/internal/source"
)

func TestHardcoverCoverRetainsPDFPanels(t *testing.T) {
	for _, pages := range []int{32, 340, 748, 800} {
		source, err := RenderPaperbackCover(sourcepkg.RepositoryEdition{Repository: "test/example", Sha: "0123456789"}, 1, 1, pages)
		if err != nil {
			t.Fatal(err)
		}
		size := gopdf.Rect{W: 1490, H: 918}
		cover, err := RenderHardcoverCover(source, pages, size, "test/example", 1)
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
		if _, err := RenderHardcoverCover(source, pages+100, size, "test/example", 1); err == nil {
			t.Fatal("mismatched paperback accepted")
		}
	}
	if _, err := RenderHardcoverCover([]byte("not a PDF"), 32, gopdf.Rect{W: 1490, H: 918}, "test/example", 1); err == nil {
		t.Fatal("invalid PDF accepted")
	}
}
