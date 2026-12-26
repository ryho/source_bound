// Convert one isolated illustration on pale paper to a transparent ink plate.
// Run: go run ./scripts/engrave [-cut 40] input.jpg output.png
package main

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"log"
	"math"
	"os"
	"strconv"
)

var cut = flag.Int("cut", 40, "minimum darkness below the paper (lower for pale subjects)")
var cutout = flag.Bool("cutout", false, "keep original colors and remove the surrounding paper")
var holes = flag.Int("fill", -1, "maximum enclosed paper area to restore, in pixels (-1 automatic, 0 off)")
var ink = flag.String("ink", "dabe79", "ink RGB hex")
var pitch = flag.Float64("pitch", 0, "diagonal hatch spacing in pixels (0 automatic, -1 contours only)")

func main() {
	flag.Parse()
	if flag.NArg() != 2 || *cut < 1 || *cut > 255 {
		log.Fatal("usage: engrave [-cutout] [-cut 40] [-ink dabe79] [-pitch 0] input.jpg output.png")
	}
	rgb, err := strconv.ParseUint(*ink, 16, 24)
	if err != nil || len(*ink) != 6 {
		log.Fatal("expected six hex digits for ink")
	}
	f, err := os.Open(flag.Arg(0))
	if err != nil {
		log.Fatal(err)
	}
	src, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		log.Fatal(err)
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	gray := image.NewGray(image.Rect(0, 0, w, h))
	var hist [256]int
	for y := range h {
		for x := range w {
			v := color.GrayModel.Convert(src.At(x+b.Min.X, y+b.Min.Y)).(color.Gray).Y
			gray.Pix[y*w+x] = v
			hist[v]++
		}
	}
	// Most of the sheet is paper. Ignore disconnected stains, signatures and rules.
	paper := 0
	for n := w * h / 2; n > hist[paper]; paper++ {
		n -= hist[paper]
	}
	threshold := paper - *cut
	if *cutout {
		threshold = paperDistance(src, gray, paper)
	}
	mask, bounds := largest(smooth(gray), threshold)
	if bounds.Empty() {
		log.Fatal("no subject found; try lowering -cut")
	}
	scale := float64(max(bounds.Dx(), bounds.Dy()))
	spacing := *pitch
	if spacing == 0 {
		spacing = max(5, scale/64)
	}
	radius := max(2, int(scale/115))
	out := image.NewNRGBA(bounds.Inset(-3))
	if *cutout {
		limit := *holes
		if limit < 0 {
			limit = max(16, bounds.Dx()*bounds.Dy()/700)
		}
		if limit > 0 {
			restoreHighlights(mask, w, bounds, limit)
		}
	}
	at := func(x, y int) float64 { return float64(gray.GrayAt(min(max(x, 0), w-1), min(max(y, 0), h-1)).Y) }
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if !mask[y*w+x] {
				continue
			}
			if *cutout {
				out.Set(x, y, src.At(x+b.Min.X, y+b.Min.Y))
				continue
			}
			// Combine the silhouette, local dark strokes and tone-dependent hatch lines.
			v := at(x, y)
			sum, edge := 0., false
			for j := -radius; j <= radius; j++ {
				for i := -radius; i <= radius; i++ {
					sum += at(x+i, y+j)
					if i*i+j*j <= max(1, radius/2)*max(1, radius/2) && (!(image.Pt(x+i, y+j).In(bounds)) || !mask[(y+j)*w+x+i]) {
						edge = true
					}
				}
			}
			contrast := sum/float64((2*radius+1)*(2*radius+1)) - v
			a := (contrast - 6) / 16
			if edge {
				a = 1
			}
			if spacing > 0 {
				tone := min(1., max(0., (float64(paper)-v-float64(*cut))/130))
				d := math.Abs(math.Remainder(float64(x+y)/math.Sqrt2, spacing))
				a = max(a, spacing*(.07+.26*tone)+.5-d)
			}
			out.SetNRGBA(x, y, color.NRGBA{uint8(rgb >> 16), uint8(rgb >> 8), uint8(rgb), uint8(255 * min(1., max(0., a)))})
		}
	}
	dest, err := os.Create(flag.Arg(1))
	if err != nil {
		log.Fatal(err)
	}
	if err := png.Encode(dest, out); err != nil {
		log.Fatal(err)
	}
	if err := dest.Close(); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("paper %d, subject %v, wrote %s\n", paper, bounds, flag.Arg(1))
}

// Flood fill the largest 8-connected component below the threshold.
func largest(g *image.Gray, limit int) ([]bool, image.Rectangle) {
	w := g.Stride
	seen := make([]bool, len(g.Pix))
	var best, q []int
	for i, v := range g.Pix {
		if seen[i] || int(v) >= limit {
			continue
		}
		q = append(q[:0], i)
		seen[i] = true
		for k := 0; k < len(q); k++ {
			x, y := q[k]%w, q[k]/w
			for j := max(0, y-1); j <= min(g.Rect.Max.Y-1, y+1); j++ {
				for l := max(0, x-1); l <= min(w-1, x+1); l++ {
					idx := j*w + l
					if !seen[idx] && int(g.Pix[idx]) < limit {
						seen[idx] = true
						q = append(q, idx)
					}
				}
			}
		}
		if len(q) > len(best) {
			best = append(best[:0], q...)
		}
	}
	clear(seen)
	var bounds image.Rectangle
	for _, i := range best {
		seen[i] = true
		x, y := i%w, i/w
		bounds = bounds.Union(image.Rect(x, y, x+1, y+1))
	}
	return seen, bounds
}

// A small box blur keeps paper grain and narrow pencil marks out of the outline.
func smooth(src *image.Gray) *image.Gray {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	r := max(1, max(w, h)/350)
	dst := image.NewGray(src.Rect)
	for y := range h {
		sum := 0
		for x := -r; x < w; x++ {
			if x+r < w {
				sum += int(src.GrayAt(x+r, y).Y)
			}
			if x > r {
				sum -= int(src.GrayAt(x-r-1, y).Y)
			}
			if x >= 0 {
				dst.Pix[y*w+x] = uint8(sum / (min(w-1, x+r) - max(0, x-r) + 1))
			}
		}
	}
	out := image.NewGray(src.Rect)
	for x := range w {
		sum := 0
		for y := -r; y < h; y++ {
			if y+r < h {
				sum += int(dst.GrayAt(x, y+r).Y)
			}
			if y > r {
				sum -= int(dst.GrayAt(x, y-r-1).Y)
			}
			if y >= 0 {
				out.Pix[y*w+x] = uint8(sum / (min(h-1, y+r) - max(0, y-r) + 1))
			}
		}
	}
	return out
}
