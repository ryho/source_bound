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
	if edition.artwork == nil {
		return libraryCover(edition, number, total, pages)
	}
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
	pdf.RectFromUpperLeftWithStyle(0, 0, size.W, size.H, "F")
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
	ownerY, titleY, volumeY := 268.0, 326.0, 408.0
	landscape := edition.artwork != nil && edition.artwork.width > edition.artwork.height
	if edition.artwork != nil {
		ownerY, titleY, volumeY = 167, 220, 265
	}
	for _, line := range []bookLine{
		{front + inset, 100, 13, "Source Bound"},
		{front + inset, ownerY, 23, owner + " /"},
		{front + inset, titleY, 40, name},
		{front + inset, volumeY, 18, fmt.Sprintf("Volume %d of %d", number, total)},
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
	artX, artWidth := front+inset, width
	if landscape {
		// Leave a quarter inch at each side of the closed front panel.
		const artInset = 18.0
		artX, artWidth = front+artInset, pageWidth-2*artInset
	}
	if err := drawCoverArtwork(&pdf, edition.artwork, artX, 289, artWidth, 390); err != nil {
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
	spineWidth := size.W - 2*(pageWidth+paperbackBleed)
	if err := drawCoverSpine(&pdf, edition.repository, number, pages, size, spineWidth); err != nil {
		return nil, err
	}
	return pdf.GetBytesPdfReturnErr()
}

// Keep Lulu's 1/8-inch clearance on either side and omit narrow spines.
func drawCoverSpine(pdf *gopdf.GoPdf, repository string, number, pages int, size gopdf.Rect, spineWidth float64) error {
	const clearance = 9.0
	fontSize := min(16, int(math.Floor(spineWidth-2*clearance)))
	if pages <= 80 || fontSize < 8 {
		return nil
	}
	if err := pdf.AddTTFFontData("Spine", goregular.TTF); err != nil {
		return err
	}
	if err := pdf.SetFont("Spine", "", fontSize); err != nil {
		return err
	}
	if err := pdf.SetCharSpacing(0); err != nil {
		return err
	}
	title := repository
	if archive, ok := zipSource(repository); ok {
		u, _ := url.Parse(archive)
		title = path.Base(u.Path)
	}
	label, err := fitBookLine(pdf, fmt.Sprintf("%s  ·  Volume %d", title, number), pageHeight-108)
	if err != nil {
		return err
	}
	length, err := pdf.MeasureTextWidth(label)
	if err != nil {
		return err
	}
	centerX, centerY := size.W/2, size.H/2
	pdf.SetTextColor(31, 61, 49)
	pdf.Rotate(-90, centerX, centerY)
	defer pdf.RotateReset()
	pdf.SetXY(centerX-length/2, centerY+float64(fontSize)*0.3)
	return pdf.Text(label)
}
