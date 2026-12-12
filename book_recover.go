package main

import (
	"crypto/sha256"
	"encoding/hex"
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
	bookRows       = 56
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

func recoverBookFile(calibrationPath, expectedSHA string, scanPaths []string) ([]byte, error) {
	if _, err := hex.DecodeString(expectedSHA); err != nil || len(expectedSHA) != sha256.Size*2 {
		return nil, errors.New("expected the file's 64-character SHA-256 from the contents")
	}
	calibration, err := openScan(calibrationPath)
	if err != nil {
		return nil, fmt.Errorf("read calibration: %w", err)
	}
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
		return nil, errors.New("expected an SB3 calibration scan")
	}
	chunks := make([][]byte, len(scanPaths))
	seen := make([]bool, len(scanPaths))
	fileID := 0
	for _, path := range scanPaths {
		scan, err := openScan(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		id, part, count, data, err := readBookPage(referenceSample, scan)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if count != len(chunks) || fileID != 0 && id != fileID || seen[part-1] {
			return nil, fmt.Errorf("%s: missing, duplicate, or mixed file pages", path)
		}
		fileID = id
		seen[part-1] = true
		chunks[part-1] = data
	}
	var data []byte
	for _, chunk := range chunks {
		data = append(data, chunk...)
	}
	if !strings.EqualFold(fmt.Sprintf("%x", sha256.Sum256(data)), expectedSHA) {
		return nil, errors.New("file checksum mismatch; the scans did not verify")
	}
	return data, nil
}

func readBookPage(reference func(int, int) glyph, scan image.Image) (id, part, parts int, data []byte, err error) {
	page, err := normalizeScan(scan)
	if err != nil {
		return 0, 0, 0, nil, err
	}
	readRow, err := scanRowReader(reference, bookSampler(page), bookColumns, bookBodyTop, bookRowHeight, bookColumns)
	if err != nil {
		return 0, 0, 0, nil, err
	}
	header := readRow(bookHeaderTop)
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
