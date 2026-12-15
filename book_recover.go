package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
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

func recoverBookFile(calibrationPath, expectedSHA, contentsPath string, scanPaths []string) ([]byte, error) {
	if _, err := hex.DecodeString(expectedSHA); contentsPath == "" && (err != nil || len(expectedSHA) != sha256.Size*2) {
		return nil, errors.New("expected the file's 64-character SHA-256 from the contents")
	}
	calibration, err := openScan(calibrationPath)
	if err != nil {
		return nil, fmt.Errorf("read calibration: %w", err)
	}
	data, err := recoverBookScans(calibration, len(scanPaths), func(i int) (image.Image, error) {
		scan, err := openScan(scanPaths[i])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", scanPaths[i], err)
		}
		return scan, nil
	})
	if err != nil {
		return nil, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	if contentsPath != "" {
		if err := verifyBookContents(contentsPath, digest); err != nil {
			return nil, err
		}
	} else if !strings.EqualFold(digest, expectedSHA) {
		return nil, errors.New("file checksum mismatch; the scans did not verify")
	}
	return data, nil
}

func recoverBookScans(calibration image.Image, pageCount int, scanAt func(int) (image.Image, error)) ([]byte, error) {
	referenceSample, err := bookCalibration(calibration)
	if err != nil {
		return nil, err
	}
	chunks := make([][]byte, pageCount)
	seen := make([]bool, pageCount)
	fileID := 0
	for i := range pageCount {
		scan, err := scanAt(i)
		if err != nil {
			return nil, fmt.Errorf("source scan %d: %w", i+1, err)
		}
		id, part, count, data, err := readBookPage(referenceSample, scan)
		if err != nil {
			return nil, fmt.Errorf("source scan %d: %w", i+1, err)
		}
		if count != len(chunks) || fileID != 0 && id != fileID || seen[part-1] {
			return nil, fmt.Errorf("source scan %d: missing, duplicate, or mixed file pages", i+1)
		}
		fileID = id
		seen[part-1] = true
		chunks[part-1] = data
	}
	var data []byte
	for _, chunk := range chunks {
		data = append(data, chunk...)
	}
	return data, nil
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

var contentsDigest = regexp.MustCompile(`(?i)\b[0-9a-f]{64}\b`)

func verifyBookContents(path, digest string) error {
	tool, err := exec.LookPath("tesseract")
	if err != nil {
		return errors.New("install Tesseract to read a contents scan, or pass the printed SHA-256 directly")
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	text, err := exec.CommandContext(ctx, tool, absolutePath, "stdout", "--psm", "6").Output()
	if ctx.Err() != nil {
		return fmt.Errorf("read contents scan: %w", ctx.Err())
	}
	if err != nil {
		return fmt.Errorf("could not read contents scan %s with Tesseract: %w", path, err)
	}
	matches := contentsDigest.FindAllString(string(text), -1)
	for _, candidate := range matches {
		if strings.EqualFold(candidate, digest) {
			return nil
		}
	}
	if len(matches) == 0 {
		return errors.New("no SHA-256 found on the contents scan; try an upright, higher-resolution scan or pass the printed SHA-256 directly")
	}
	return errors.New("file checksum mismatch; check the contents page and source scans or pass the printed SHA-256 directly")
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
	return decodeBookPage(readRow)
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
