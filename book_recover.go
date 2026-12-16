package main

import (
	"errors"
	"fmt"
	"image"
	"os"
	"strings"
)

const (
	bookGridLeft   = 42
	bookCellPixels = 22
	bookColumns    = 96
	bookRowHeight  = 11
	bookRows       = 59
	bookHeaderTop  = 76
	bookBodyTop    = 96
)

func openScan(path string) (image.Image, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	scan, _, err := image.Decode(file)
	return scan, err
}

func bookSampler(page *image.Gray) func(int, int) glyph {
	return func(top, col int) glyph {
		return sampleGrid(page, top, col, bookGridLeft, bookCellPixels, bookRowHeight)
	}
}

func bookCalibration(calibration image.Image) (func(int, int) glyph, error) {
	reference, err := normalizeScan(calibration)
	if err != nil {
		return nil, err
	}
	referenceSample := bookSampler(reference)
	readCalibration, err := scanRowReader(referenceSample, referenceSample, bookColumns, bookBodyTop, bookRowHeight, bookColumns)
	if err != nil {
		return nil, err
	}
	if readCalibration(bookHeaderTop) != "SB3 CALIBRATION" {
		return nil, errors.New("the first scan must be the calibration page")
	}
	return referenceSample, nil
}

func decodeBookPage(readRow func(int) string) (id, part, parts int, data []byte, err error) {
	header := readRow(bookHeaderTop)
	// The metadata line can use the file type's comment delimiters.
	if prefix, body, ok := strings.Cut(header, " SB3 "); ok {
		suffix := map[string]string{"/*": "*/", "<!--": "-->", "(*": "*)", "<%!--": "--%>"}[prefix]
		if suffix == "" {
			header = "SB3 " + body
		} else if body, ok := strings.CutSuffix(body, " "+suffix); ok {
			header = "SB3 " + body
		}
	}
	var rows int
	var mask uint64
	_, err = fmt.Sscanf(header, "SB3 %d %d %d %d %x", &id, &part, &parts, &rows, &mask)
	if err != nil || id < 1 || part < 1 || part > parts || rows < 1 || rows > bookRows || mask>>rows != 0 ||
		header != fmt.Sprintf("SB3 %d %d %d %d %x", id, part, parts, rows, mask) {
		return 0, 0, 0, nil, errors.New("unreadable SB3 page header; check scan alignment")
	}
	for i := 0; i < rows; i++ {
		line, err := decodeLine(readRow(bookBodyTop + i*bookRowHeight))
		if err != nil {
			return 0, 0, 0, nil, fmt.Errorf("row %d: %w", i+1, err)
		}
		data = append(data, line...)
		if mask&(1<<i) != 0 {
			data = append(data, '\n')
		}
	}
	return id, part, parts, data, nil
}
