package book

import (
	"errors"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"math/bits"
	"slices"
	"strings"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	coverpkg "sourcebound/internal/cover"
)

// Sample each fixed-width cell at four pixels per point. Each uint32 holds
// one horizontal row of ink, so XOR and popcount compare whole glyphs.
const pixelsPerPoint = 4

type glyph [bookRowHeight * pixelsPerPoint]uint32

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

func letterAspect(b image.Rectangle) bool {
	return !b.Empty() && math.Abs(float64(b.Dx())/float64(b.Dy())-float64(coverpkg.PageWidth)/coverpkg.PageHeight) <= 0.008
}

// Detect a light sheet surrounded by a darker scanner bed. Sample away from
// corners and use median edges so dust and printed marks don't set the crop.
// Require all four margins and Letter proportions before changing the grid.
func ScanBounds(scan image.Image) image.Rectangle {
	b := scan.Bounds()
	if b.Dx() < 100 || b.Dy() < 100 {
		return b
	}
	edge := func(origin, along, inward image.Point, span, depth int) int {
		var offsets [17]int
		for i := range offsets {
			p := origin.Add(along.Mul((i + 2) * span / (len(offsets) + 3)))
			for d := 0; d < depth/6; d++ {
				if color.GrayModel.Convert(scan.At(p.X, p.Y)).(color.Gray).Y >= 175 {
					offsets[i] = d
					break
				}
				p = p.Add(inward)
			}
		}
		slices.Sort(offsets[:])
		return offsets[len(offsets)/2]
	}
	x, y := image.Pt(1, 0), image.Pt(0, 1)
	left := edge(b.Min, y, x, b.Dy(), b.Dx())
	if left == 0 {
		return b
	}
	right := edge(image.Pt(b.Max.X-1, b.Min.Y), y, x.Mul(-1), b.Dy(), b.Dx())
	top := edge(b.Min, x, y, b.Dx(), b.Dy())
	bottom := edge(image.Pt(b.Min.X, b.Max.Y-1), x, y.Mul(-1), b.Dx(), b.Dy())
	sheet := image.Rectangle{Min: b.Min.Add(image.Pt(left, top)), Max: b.Max.Sub(image.Pt(right, bottom))}
	if min(right, top, bottom) > 0 && letterAspect(sheet) {
		return sheet
	}
	return b
}

func normalizeScan(scan image.Image) (*image.Gray, error) {
	b := ScanBounds(scan)
	if !letterAspect(b) {
		return nil, errors.New("expected an upright, uncropped US Letter image")
	}
	page := image.NewGray(image.Rect(0, 0, coverpkg.PageWidth*pixelsPerPoint, coverpkg.PageHeight*pixelsPerPoint))
	// White paper also gives transparent PNGs the same background as print.
	draw.Draw(page, page.Bounds(), image.White, image.Point{}, draw.Src)
	// Avoid a full-page floating-point scratch buffer per scan in the 512 MiB API Lambda.
	draw.ApproxBiLinear.Scale(page, page.Bounds(), scan, b, draw.Over, nil)

	return page, nil
}

func scanRowReader(referenceSample, pageSample func(int, int) glyph, referenceWidth, referenceTop, referenceHeight, rowWidth int) (func(int) string, error) {
	var reference [len(Alphabet)]glyph
	var tops, bottoms [len(Alphabet)]int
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
						row[col], best = Alphabet[i], d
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
