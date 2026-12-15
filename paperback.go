package main

import (
	"fmt"
	"math"
	"net/url"
	"path"
	"strings"

	"github.com/signintech/gopdf"
	"golang.org/x/image/font/gofont/goregular"
)

const (
	paperbackBleed   = 9.0 // 0.125 inches at 72 points per inch.
	paperbackPackage = "0850X1100BWSTDPB060UW444MXX"
)

func paperbackCoverSize(pages int) gopdf.Rect {
	// Lulu's 444 pages-per-inch, perfect-bound paperback spine.
	spine := (float64(pages)/444 + 0.06) * 72
	return gopdf.Rect{W: math.Round(2*pageWidth + spine + 2*paperbackBleed), H: pageHeight + 2*paperbackBleed}
}

func renderPaperbackCover(edition repositoryEdition, number, total, pages int) ([]byte, error) {
	size := paperbackCoverSize(pages)
	var pdf gopdf.GoPdf
	pdf.Start(gopdf.Config{PageSize: size})
	pdf.AddPage()
	if err := pdf.AddTTFFontData("Title", goregular.TTF); err != nil {
		return nil, err
	}
	front := size.W - paperbackBleed - pageWidth
	inset := 54.0
	width := pageWidth - 2*inset
	write := func(x, y float64, size int, content string) error {
		if err := pdf.SetFont("Title", "", size); err != nil {
			return err
		}
		text, err := fitBookLine(&pdf, content, width)
		if err != nil {
			return err
		}
		pdf.SetXY(x, y)
		return pdf.Text(text)
	}
	pdf.SetFillColor(235, 234, 222)
	pdf.RectFromUpperLeftWithStyle(front, 0, size.W-front, size.H, "F")
	pdf.SetStrokeColor(40, 84, 66)
	pdf.SetLineWidth(2)
	pdf.Line(front+inset, 122, size.W-paperbackBleed-inset, 122)
	pdf.SetTextColor(31, 61, 49)
	owner, name, _ := strings.Cut(edition.repository, "/")
	sourceLabel, digestLabel := "GitHub source snapshot", "Commit "
	if archive, ok := zipSource(edition.repository); ok {
		u, _ := url.Parse(archive)
		owner, name = u.Host, path.Base(u.Path)
		sourceLabel, digestLabel = "ZIP source snapshot", "SHA-256 "
	}
	for _, line := range []bookLine{
		{front + inset, 100, 13, "Source Bound"},
		{front + inset, 268, 23, owner + " /"},
		{front + inset, 326, 40, name},
		{front + inset, 408, 18, fmt.Sprintf("Volume %d of %d", number, total)},
		{front + inset, 705, 12, sourceLabel},
		{paperbackBleed + inset, 100, 20, "About this volume"},
		{paperbackBleed + inset, 157, 13, strings.TrimPrefix(repositorySourceURL(edition.repository), "https://")},
		{paperbackBleed + inset, 190, 11, digestLabel + edition.sha},
		{paperbackBleed + inset, 223, 12, fmt.Sprintf("Volume %d of %d · %d interior pages", number, total, pages)},
	} {
		if err := write(line.x, line.y, line.size, line.text); err != nil {
			return nil, err
		}
	}
	if err := drawCoverArtwork(&pdf, edition.artwork, front+inset, 438, width, 225); err != nil {
		return nil, err
	}
	if art := edition.artwork; art != nil {
		for _, line := range []bookLine{
			{paperbackBleed + inset, 300, 12, "Cover artwork"},
			{paperbackBleed + inset, 326, 12, art.Title},
			{paperbackBleed + inset, 350, 11, art.Artist + ", " + art.Date},
			{paperbackBleed + inset, 374, 11, "National Gallery of Art, Index of American Design"},
			{paperbackBleed + inset, 398, 10, "Public domain / " + art.Accession + " / NGA " + art.ID},
		} {
			if err := write(line.x, line.y, line.size, line.text); err != nil {
				return nil, err
			}
		}
		pdf.AddExternalLink(art.sourceURL(), paperbackBleed+inset, 312, width, 100)
	}
	return pdf.GetBytesPdfReturnErr()
}
