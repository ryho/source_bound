package cover

import (
	"math"

	"github.com/signintech/gopdf"

	sourcepkg "sourcebound/internal/source"
)

const (
	PaperbackBleed   = 9.0 // 0.125 inches at 72 points per inch.
	PaperbackPackage = "0850X1100BWSTDPB060UW444MXX"
)

func paperbackCoverSize(pages int) gopdf.Rect {
	// Lulu's 444 pages-per-inch, perfect-bound paperback spine.
	spine := (float64(pages)/444 + 0.06) * 72
	return gopdf.Rect{W: math.Round(2*PageWidth + spine + 2*PaperbackBleed), H: PageHeight + 2*PaperbackBleed}
}

func RenderPaperbackCover(edition sourcepkg.RepositoryEdition, number, total, pages int) ([]byte, error) {
	return libraryCover(edition, number, total, pages)
}
