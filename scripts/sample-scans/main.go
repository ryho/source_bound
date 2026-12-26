// Run go run ./scripts/sample-scans from the repository root with Poppler installed.
// These are reproducible test fixtures, not captures from physical equipment.
package main

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"log"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"

	"github.com/signintech/gopdf"
)

const dir = "site/sample/"

// Leave the full 300 DPI sheet intact inside a larger scan area.
const bedWidth, bedHeight = 2700, 3450

func main() {
	if err := generate(); err != nil {
		log.Fatal(err)
	}
}

func generate() error {
	var pdf gopdf.GoPdf
	size := gopdf.Rect{W: bedWidth * 72.0 / 300, H: bedHeight * 72.0 / 300}
	pdf.Start(gopdf.Config{PageSize: size})
	// Page 3 is the reverse of the calibration sheet. Pages 5 and 6 share a sheet.
	pages := map[int]*image.Gray{}
	for n := 3; n <= 6; n++ {
		cmd := exec.Command("pdftoppm", "-f", fmt.Sprint(n), "-singlefile", "-r", "300", "-gray", "-png", dir+"recovery-sample.pdf")
		cmd.Stderr = os.Stderr
		raw, err := cmd.Output()
		if err != nil {
			return err
		}
		im, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			return err
		}
		if im.Bounds() != image.Rect(0, 0, 2550, 3300) {
			return fmt.Errorf("expected 300 DPI grayscale Letter page, got %T %v", im, im.Bounds())
		}
		gray := image.NewGray(im.Bounds())
		draw.Draw(gray, gray.Bounds(), im, image.Point{}, draw.Src)
		pages[n] = gray
	}
	for i, name := range []string{"04-calibration.jpg", "05-contents.jpg", "06-source.jpg"} {
		front := i + 4
		reverse := []int{3, 6, 5}[i]
		page := scan(pages[front], pages[reverse], front)
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, page, &jpeg.Options{Quality: 83}); err != nil {
			return err
		}
		if err := os.WriteFile(dir+name, buf.Bytes(), 0644); err != nil {
			return err
		}
		holder, err := gopdf.ImageHolderByBytes(buf.Bytes())
		if err != nil {
			return err
		}
		pdf.AddPage()
		if err := pdf.ImageByHolder(holder, 0, 0, &size); err != nil {
			return err
		}
	}
	return pdf.WritePdf(dir + "simulated-scans.pdf")
}

func scan(front, back *image.Gray, n int) *image.Gray {
	rng := rand.New(rand.NewPCG(300, uint64(n)))
	w, h := front.Rect.Dx(), front.Rect.Dy()
	out := image.NewGray(front.Rect)
	// Independent feed angles and offsets for upright, closely aligned sheets.
	angle := (rng.Float64() - .5) * .0014
	dx, dy := rng.Float64()-.5, rng.Float64()-.5
	shade := make([]float64, w)
	for x := range shade {
		edge := x
		if n%2 == 0 {
			edge = w - 1 - x
		}
		shade[x] = 36*math.Exp(-float64(edge)/48) + 8*math.Exp(-float64(w-1-edge)/16) + 1.6*math.Sin(float64(x)/210) + rng.NormFloat64()*.55
	}
	for y := 0; y < h; y++ {
		white := 245 + 2*math.Sin(float64(y)/180) - 14*math.Exp(-float64(min(y, h-1-y))/22)
		shift := dx + angle*float64(y-h/2)
		for x := 0; x < w; x++ {
			// Bilinear sampling softens the ink edges. A small grayscale signal from
			// the mirrored reverse side approximates light passing through paper.
			sx, sy := float64(x)+shift, float64(y)+dy-angle*float64(x-w/2)
			ix, iy := int(math.Floor(sx)), int(math.Floor(sy))
			fx, fy := sx-float64(ix), sy-float64(iy)
			p := min(max(iy, 0), h-2)*w + min(max(ix, 0), w-2)
			a := (1-fx)*float64(front.Pix[p]) + fx*float64(front.Pix[p+1])
			b := (1-fx)*float64(front.Pix[p+w]) + fx*float64(front.Pix[p+w+1])
			ink := 255 - ((1-fy)*a + fy*b)
			ghost := 255 - back.Pix[y*w+w-1-x]
			v := white - shade[x] - .87*ink - .055*float64(ghost) + 3.2*rng.NormFloat64()
			out.Pix[y*w+x] = uint8(min(255, max(0, v)))
		}
	}
	// Position each sheet independently, with a soft shadow on the scanner bed.
	left, top := 50+rng.IntN(51), 50+rng.IntN(51)
	bed := image.NewGray(image.Rect(0, 0, bedWidth, bedHeight))
	paper := out.Bounds().Add(image.Pt(left, top))
	draw.Draw(bed, paper, out, image.Point{}, draw.Src)
	for y := 0; y < bedHeight; y++ {
		for x := 0; x < bedWidth; x++ {
			if image.Pt(x, y).In(paper) {
				x = paper.Max.X - 1
				continue
			}
			dx := max(left-x, x-paper.Max.X+1, 0)
			dy := max(top-y, y-paper.Max.Y+1, 0)
			shadow := 42 * math.Exp(-math.Hypot(float64(dx), float64(dy))/10)
			bed.Pix[y*bedWidth+x] = uint8(112 - shadow + 3*rng.NormFloat64() + 4*math.Sin(float64(x)/400))
		}
	}
	return bed
}
