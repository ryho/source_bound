package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/signintech/gopdf"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
)

func render(name string, data []byte) ([]byte, error) {
	rows := bytes.Split(data, []byte{'\n'})
	if len(rows) > maxRows {
		return nil, fmt.Errorf("SB1 supports %d rows; file needs %d", maxRows, len(rows))
	}

	var pdf gopdf.GoPdf
	pdf.Start(gopdf.Config{PageSize: gopdf.Rect{W: pageWidth, H: pageHeight}})
	pdf.AddPage()
	if err := pdf.AddTTFFontData("Title", goregular.TTF); err != nil {
		return nil, err
	}
	if err := pdf.AddTTFFontData("Listing", gomono.TTF); err != nil {
		return nil, err
	}
	label := func(x, baseline float64, size int, text string) error {
		if err := pdf.SetFont("Title", "", size); err != nil {
			return err
		}
		pdf.SetXY(x, baseline)
		return pdf.Text(text)
	}
	grid := func(top int, text string) error {
		if err := pdf.SetFont("Listing", "", 10); err != nil {
			return err
		}
		for col, c := range text {
			glyph := string(c)
			width, err := pdf.MeasureTextWidth(glyph)
			if err != nil {
				return err
			}
			pdf.SetXY(float64(left+col*cellWidth)+(cellWidth-width)/2, float64(top+11))
			if err := pdf.Text(glyph); err != nil {
				return err
			}
		}
		return nil
	}
	if err := pdf.SetFont("Title", "", 18); err != nil {
		return nil, err
	}
	title := []rune(strings.ToValidUTF8(name, "?"))
	for {
		width, err := pdf.MeasureTextWidth(string(title))
		if err != nil {
			return nil, err
		}
		if width <= pageWidth-2*left {
			break
		}
		title = append(title[:len(title)-4], '.', '.', '.')
	}
	for _, l := range []struct {
		y, size int
		text    string
	}{
		{43, 9, "SOURCEBOUND   /   SOURCE EDITION"},
		{76, 18, string(title)},
		{598, 9, "CHARACTER REFERENCE"},
		{669, 9, "FILE CHECKSUM   /   SHA-256"},
		{745, 9, "Sourcebound format 1   /   Full-page scan   /   US Letter"},
	} {
		if err := label(left, float64(l.y), l.size, l.text); err != nil {
			return nil, err
		}
	}
	if err := label(540, 745, 9, "1 / 1"); err != nil {
		return nil, err
	}
	if err := grid(headerTop, fmt.Sprintf("SB1 %d", len(rows))); err != nil {
		return nil, err
	}
	for i, row := range rows {
		line := encodeLine(row)
		if len(line) > columns {
			return nil, fmt.Errorf("row %d needs %d encoded cells; SB1 supports %d", i+1, len(line), columns)
		}
		if err := grid(bodyTop+i*rowHeight, line); err != nil {
			return nil, err
		}
	}
	if err := grid(alphabetTop, alphabet[:columns]); err != nil {
		return nil, err
	}
	if err := grid(alphabetTop+rowHeight, alphabet[columns:]); err != nil {
		return nil, err
	}
	if err := grid(digestTop, fmt.Sprintf("%x", sha256.Sum256(data))); err != nil {
		return nil, err
	}
	return pdf.GetBytesPdfReturnErr()
}
