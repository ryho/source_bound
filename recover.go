package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"math/bits"
	"strconv"
	"strings"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

// Sample each 8-point cell at four pixels per point. Each uint32 holds
// one horizontal row of ink, so XOR and popcount compare whole glyphs.
const pixelsPerPoint = 4

type glyph [rowHeight * pixelsPerPoint]uint32

func sample(page *image.Gray, top, col int) (g glyph) {
	return sampleGrid(page, top, col, left, cellWidth*pixelsPerPoint, rowHeight)
}

func sampleGrid(page *image.Gray, top, col, gridLeft, cellPixels, height int) (g glyph) {
	x := gridLeft*pixelsPerPoint + col*cellPixels
	for y := 0; y < height*pixelsPerPoint; y++ {
		offset := page.PixOffset(x, top*pixelsPerPoint+y)
		for _, p := range page.Pix[offset : offset+cellPixels] {
			g[y] <<= 1
			if p < 165 {
				g[y] |= 1
			}
		}
	}
	return g
}

// Rasterizers can round the same glyph to different neighboring pixels at
// different positions on the page. Compare a one-pixel neighborhood.
func shiftedSamples(g glyph) [9]glyph {
	var samples [9]glyph
	for dy := -1; dy <= 1; dy++ {
		for y, row := range g {
			dest := y + dy
			if dest < 0 || dest >= len(g) {
				continue
			}
			i := (dy + 1) * 3
			samples[i][dest] = row >> 1
			samples[i+1][dest] = row
			samples[i+2][dest] = row << 1
		}
	}
	return samples
}

// Baseline and descenders distinguish glyphs with similar outlines (O/Q, I/l).
func verticalSpan(g glyph) (int, int) {
	top, bottom := len(g), -1
	for y, ink := range g {
		if bits.OnesCount32(ink) >= 2 {
			if y < top {
				top = y
			}
			bottom = y
		}
	}
	return top, bottom
}

// Ignore a one-pixel rounding difference when comparing edges.
func edgeDifference(a, b int) int {
	return max(0, max(a-b, b-a)-1)
}

func distance(a, b *glyph, cutoff int) int {
	sum := 0
	for y, row := range a {
		sum += bits.OnesCount32(row ^ b[y])
		if sum >= cutoff {
			break
		}
	}
	return sum
}

func normalizeScan(scan image.Image) (*image.Gray, error) {
	b := scan.Bounds()
	if b.Empty() || math.Abs(float64(b.Dx())/float64(b.Dy())-float64(pageWidth)/pageHeight) > 0.008 {
		return nil, errors.New("expected an upright, uncropped US Letter image")
	}
	page := image.NewGray(image.Rect(0, 0, pageWidth*pixelsPerPoint, pageHeight*pixelsPerPoint))
	// White paper also gives transparent PNGs the same background as print.
	draw.Draw(page, page.Bounds(), image.White, image.Point{}, draw.Src)
	draw.CatmullRom.Scale(page, page.Bounds(), scan, b, draw.Over, nil)

	return page, nil
}

func scanRowReader(referenceSample, pageSample func(int, int) glyph, referenceWidth, referenceTop, referenceHeight, rowWidth int) (func(int) string, error) {
	var reference [len(alphabet)]glyph
	var tops, bottoms [len(alphabet)]int
	seen := make(map[glyph]bool, len(reference))
	for i := range reference {
		g := referenceSample(referenceTop+(i/referenceWidth)*referenceHeight, i%referenceWidth)
		if seen[g] {
			return nil, errors.New("unreadable character reference; check scan alignment")
		}
		reference[i] = g
		tops[i], bottoms[i] = verticalSpan(g)
		seen[g] = true
	}
	return func(top int) string {
		row := make([]byte, rowWidth)
		for col := range row {
			g := pageSample(top, col)
			best := math.MaxInt
			samples := shiftedSamples(g)
			topEdge, bottomEdge := verticalSpan(g)
			for i := range reference {
				penalty := 12 * (edgeDifference(topEdge, tops[i]) + edgeDifference(bottomEdge, bottoms[i]))
				for j := range samples {
					d := penalty + distance(&samples[j], &reference[i], best-penalty)
					if d < best {
						row[col], best = alphabet[i], d
					}
				}
				if best == 0 {
					break
				}
			}
		}
		return strings.TrimRight(string(row), " ")
	}, nil
}

func recoverPage(scan image.Image) ([]byte, error) {
	page, err := normalizeScan(scan)
	if err != nil {
		return nil, err
	}
	pageSample := func(top, col int) glyph { return sample(page, top, col) }
	readRow, err := scanRowReader(pageSample, pageSample, columns, alphabetTop, rowHeight, columns)
	if err != nil {
		return nil, err
	}
	header := readRow(headerTop)
	count, newlines, err := parsePageHeader(header)
	if err != nil {
		return nil, err
	}
	var data []byte
	for i := 0; i < count; i++ {
		line, err := decodeLine(readRow(bodyTop + i*rowHeight))
		if err != nil {
			return nil, fmt.Errorf("row %d: %w", i+1, err)
		}
		data = append(data, line...)
		if newlines&(1<<i) != 0 {
			data = append(data, '\n')
		}
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != readRow(digestTop) {
		return nil, errors.New("checksum mismatch; scan did not verify")
	}
	return data, nil
}

func parsePageHeader(header string) (count int, newlines uint32, err error) {
	badHeader := errors.New("unreadable Source Bound page header; check scan alignment")
	fields := strings.Split(header, " ")
	if len(fields) < 2 {
		return 0, 0, badHeader
	}
	count, err = strconv.Atoi(fields[1])
	if err != nil || count < 1 || count > maxRows {
		return 0, 0, badHeader
	}
	if header == fmt.Sprintf("SB1 %d", count) {
		return count, (uint32(1) << (count - 1)) - 1, nil
	}
	if len(fields) == 3 && fields[0] == "SB2" {
		mask, err := strconv.ParseUint(fields[2], 16, maxRows)
		if err == nil && mask < 1<<count && header == fmt.Sprintf("SB2 %d %x", count, mask) {
			return count, uint32(mask), nil
		}
	}
	return 0, 0, badHeader
}
