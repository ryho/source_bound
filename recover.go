package main

import (
	"bytes"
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
	x := (left + col*cellWidth) * pixelsPerPoint
	for y := range g {
		offset := page.PixOffset(x, top*pixelsPerPoint+y)
		for _, p := range page.Pix[offset : offset+cellWidth*pixelsPerPoint] {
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

func recoverPage(scan image.Image) ([]byte, error) {
	b := scan.Bounds()
	if b.Empty() || math.Abs(float64(b.Dx())/float64(b.Dy())-float64(pageWidth)/pageHeight) > 0.008 {
		return nil, errors.New("expected an upright, uncropped US Letter image")
	}
	page := image.NewGray(image.Rect(0, 0, pageWidth*pixelsPerPoint, pageHeight*pixelsPerPoint))
	// White paper also gives transparent PNGs the same background as print.
	draw.Draw(page, page.Bounds(), image.White, image.Point{}, draw.Src)
	draw.CatmullRom.Scale(page, page.Bounds(), scan, b, draw.Over, nil)

	var reference [len(alphabet)]glyph
	var tops, bottoms [len(alphabet)]int
	seen := make(map[glyph]bool, len(reference))
	for i := range reference {
		g := sample(page, alphabetTop+(i/columns)*rowHeight, i%columns)
		if seen[g] {
			return nil, errors.New("unreadable character reference; check scan alignment")
		}
		reference[i] = g
		tops[i], bottoms[i] = verticalSpan(g)
		seen[g] = true
	}
	readRow := func(top int) string {
		var row [columns]byte
		for col := range row {
			g := sample(page, top, col)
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
		return strings.TrimRight(string(row[:]), " ")
	}
	header := readRow(headerTop)
	count, err := strconv.Atoi(strings.TrimPrefix(header, "SB1 "))
	if err != nil || count < 1 || count > maxRows || header != fmt.Sprintf("SB1 %d", count) {
		return nil, errors.New("unreadable SB1 header or row count; check scan alignment")
	}
	lines := make([][]byte, count)
	for i := range lines {
		lines[i], err = decodeLine(readRow(bodyTop + i*rowHeight))
		if err != nil {
			return nil, fmt.Errorf("row %d: %w", i+1, err)
		}
	}
	data := bytes.Join(lines, []byte{'\n'})
	if fmt.Sprintf("%x", sha256.Sum256(data)) != readRow(digestTop) {
		return nil, errors.New("checksum mismatch; scan did not verify")
	}
	return data, nil
}
