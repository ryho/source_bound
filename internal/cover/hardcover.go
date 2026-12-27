package cover

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"sourcebound/assets"

	"github.com/signintech/gopdf"
)

const HardcoverCoverName = "cover-hardcover-v1"

// Retain the existing artwork and typography as vector PDF panels. Only the
// back/front panels are reused: the paperback spine and bleed are discarded.
// Lulu supplies the complete casewrap size, including its wrap and spine.
func RenderHardcoverCover(source []byte, pages int, size gopdf.Rect, repository string, number int) ([]byte, error) {
	return WrapHardcover(source, pages, size, repository, number, 1, "")
}

func WrapHardcover(source []byte, pages int, size gopdf.Rect, repository string, number, total int, color string, title ...string) (data []byte, err error) {
	defer func() {
		if p := recover(); p != nil {
			data = nil
			err = fmt.Errorf("import paperback cover: %v", p)
		}
	}()
	const wrap = 54.0 // Lulu casewrap: 0.75-inch outer wrap on every edge.
	if size.W < 2*PageWidth+2*wrap || size.W > 1800 || math.Abs(size.H-(PageHeight+2*wrap)) > 36 {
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
	top := (size.H - PageHeight) / 2
	front := size.W - top - PageWidth
	// Older snapshots have no cover color and need their original cream wrap.
	if color == "" {
		pdf.SetFillColor(235, 234, 222)
	} else {
		pdf.SetFillColor(CoverColors[color].channels())
	}
	pdf.RectFromUpperLeftWithStyle(0, 0, size.W, size.H, "F")
	for _, panel := range []struct{ target, source float64 }{{top, PaperbackBleed}, {front, expected.W - PaperbackBleed - PageWidth}} {
		x := panel.target
		pdf.SaveGraphicsState()
		pdf.ClipPolygon([]gopdf.Point{{X: x, Y: top}, {X: x + PageWidth, Y: top}, {X: x + PageWidth, Y: top + PageHeight}, {X: x, Y: top + PageHeight}})
		pdf.UseImportedTemplate(template, x-panel.source, top-PaperbackBleed, expected.W, expected.H)
		pdf.RestoreGraphicsState()
	}
	// The 0.125-inch board overhang on the outer edge of each panel
	// consumes part of the space between the imported Letter panels.
	spineWidth := front - top - PageWidth - 2*9
	if err := pdf.AddTTFFontData("Library", assets.LibrarySerif); err != nil {
		return nil, err
	}
	b := Binding{P: &pdf}
	bookTitle := ""
	if len(title) > 0 {
		bookTitle = title[0]
	}
	b.spine(size, spineWidth, pages, repository, number, total, bookTitle)
	if b.Err != nil {
		return nil, b.Err
	}
	return pdf.GetBytesPdfReturnErr()
}
