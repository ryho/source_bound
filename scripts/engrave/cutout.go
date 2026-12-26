package main

import (
	"image"
	"image/color"
)

// Estimate the paper color from pixels near median brightness. Include hue
// changes so saturated paint of similar brightness survives the threshold.
func paperDistance(src image.Image, g *image.Gray, paper int) int {
	var r, gc, b, n int
	pixel := func(i int) color.NRGBA {
		return color.NRGBAModel.Convert(src.At(src.Bounds().Min.X+i%g.Stride, src.Bounds().Min.Y+i/g.Stride)).(color.NRGBA)
	}
	for i, v := range g.Pix {
		if int(v) < paper-2 || int(v) > paper+2 {
			continue
		}
		c := pixel(i)
		r += int(c.R)
		gc += int(c.G)
		b += int(c.B)
		n++
	}
	r /= n
	gc /= n
	b /= n
	for i := range g.Pix {
		c := pixel(i)
		d := max(r-int(c.R), gc-int(c.G), b-int(c.B), 0)
		g.Pix[i] = uint8(255 - d)
	}
	return 255 - *cut
}

// Fill small enclosed gaps in paint, keeping through-holes such as handles.
func restoreHighlights(mask []bool, w int, bounds image.Rectangle, limit int) {
	visited := make([]bool, len(mask))
	var q []int
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			i := y*w + x
			if mask[i] || visited[i] {
				continue
			}
			visited[i] = true
			q = append(q[:0], i)
			outside := false
			for j := 0; j < len(q); j++ {
				k := q[j]
				a, b := k%w, k/w
				if a == bounds.Min.X || b == bounds.Min.Y || a == bounds.Max.X-1 || b == bounds.Max.Y-1 {
					outside = true
				}
				for _, p := range []image.Point{{a - 1, b}, {a + 1, b}, {a, b - 1}, {a, b + 1}} {
					m := p.Y*w + p.X
					if p.In(bounds) && !mask[m] && !visited[m] {
						visited[m] = true
						q = append(q, m)
					}
				}
			}
			if !outside && len(q) <= limit {
				for _, k := range q {
					mask[k] = true
				}
			}
		}
	}
}
