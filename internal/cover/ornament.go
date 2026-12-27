package cover

import (
	"crypto/sha256"
	"fmt"
	"math"
	"strings"

	"github.com/signintech/gopdf"
)

// Each curve is a cubic Bezier. Sharing the geometry keeps the browser preview,
// paperback, hardcover and interior in sync without a second generator in JS.
type curve [4]complex128

type Ornament struct {
	Name, Description string
	Curves            []curve
}

func polar(r, a float64) complex128 { return complex(r*math.Cos(a), r*math.Sin(a)) }

const turn = 2 * math.Pi

// Interpolate a closed path with uniform Catmull-Rom tangents.
func (o *Ornament) loop(n int, point func(float64) complex128) {
	step := turn / float64(n)
	a, b, c := point(-step), point(0), point(step)
	for j := range n {
		d := point(float64(j+2) * step)
		o.Curves = append(o.Curves, curve{b, b + (c-a)/6, c - (d-b)/6, c})
		a, b, c = b, c, d
	}
}

func MakeOrnament(repo, sha string, volume int) Ornament {
	// Walk a permutation of all eight families before repeating one. Vary the
	// parameters separately so later volumes also have their own drawings.
	base := sha256.Sum256([]byte(repo + "\x00" + sha))
	v := max(volume, 1) - 1
	family := (int(base[0]) + v*(2*int(base[1])+1)) % 8
	seed := sha256.Sum256([]byte(fmt.Sprintf("%x/%d", base, v)))
	unit := func(i int) float64 { return float64(seed[i]) / 255 }
	spin := polar(1, unit(0)*turn)
	lobes := float64(5 + seed[1]%8)
	depth := .12 + .15*unit(2)
	var o Ornament
	switch family {
	case 0:
		o.Name = "Pinwheel"
		o.Description = "Opposing Bezier curves bend around a common center to form a rotating fan."
		for i := range 72 {
			a := turn * float64(i) / 72
			z := polar(1-depth+depth*math.Cos(lobes*a), a)
			t := polar(.28+.38*unit(3), a+turn/4)
			o.Curves = append(o.Curves, curve{z, t, -t, -z})
		}
	case 1:
		o.Name = "Orbital rings"
		o.Description = "A single ellipse turns through equal angles to weave a ring around an open center."
		for i := range 36 {
			rot := polar(1, turn*float64(i)/72)
			o.loop(12, func(t float64) complex128 { return rot * complex(math.Cos(t), (.23+.3*unit(3))*math.Sin(t)) })
		}
	case 2:
		o.Name = "Compass rose"
		o.Description = "Nested polar curves form a compass whose points alternate in length."
		lobes = 2 * math.Round(lobes/2)
		for i := range 16 {
			u := float64(i) / 16
			o.loop(int(lobes)*12, func(t float64) complex128 {
				return polar((.27+.27*u+(.6-.56*u)*math.Pow((1+math.Cos(lobes*t))/2, 2+unit(3)))*(1+depth*math.Cos(lobes*t/2)), t)
			})
		}
	case 3:
		o.Name = "Woven knot"
		o.Description = "Two oscillations trace a Lissajous knot. Each pass shifts the crossing points."
		for i := range 12 {
			q := float64(i) * (.07 + .05*unit(3))
			o.loop(48, func(t float64) complex128 {
				return complex(math.Sin(2*t+.4+unit(2))+.36*math.Cos(3*t+q), math.Sin(3*t)+.36*math.Cos(2*t+q))
			})
		}
	case 4:
		o.Name = "Nautilus"
		o.Description = "Each ellipse grows and turns a little farther than the last, tracing a spiral shell."
		for i := range 54 {
			r := .08 + .92*float64(i)/53
			z := polar(r, float64(i)*(.145+.062*unit(3)))
			o.loop(12, func(t float64) complex128 { return z * complex(.65+.45*math.Cos(t), (.24+.16*unit(2))*math.Sin(t)) })
		}
	case 5:
		o.Name = "Dahlia"
		o.Description = "Successive rings of petals turn as they shrink toward the center."
		for i := range 17 {
			u := float64(i) / 17
			o.loop(int(lobes)*8, func(t float64) complex128 {
				return polar((1-.76*u)*(1+(.19+depth)*math.Cos(lobes*t+float64(i)*(.21+.26*unit(3)))), t)
			})
		}
	case 6:
		o.Name = "Spirograph"
		o.Description = "A point on a rolling circle traces looping paths inside a larger circle."
		for i := range 9 {
			u := float64(i) / 8
			o.loop(int(lobes)*10, func(t float64) complex128 { return polar(.62, t) + polar(.26+depth*u, (1-lobes)*t+u*unit(3)) })
		}
	case 7:
		o.Name = "Turned squares"
		o.Description = "Nested squares turn a little at each step, forming a spiral of straight edges."
		for i := range 22 {
			radius := math.Pow(.91, float64(i))
			angle := float64(i) * (.045 + .018*unit(3))
			for side := range 4 {
				a := angle + float64(side)*turn/4
				start, end := polar(radius, a), polar(radius, a+turn/4)
				o.Curves = append(o.Curves, curve{start, start, end, end})
			}
		}
	}
	// Center even asymmetric designs and fit the control hull into a unit square.
	left, right, top, bottom := 2., -2., 2., -2.
	for i, c := range o.Curves {
		for j, z := range c {
			z *= spin
			o.Curves[i][j] = z
			left = min(left, real(z))
			right = max(right, real(z))
			top = min(top, imag(z))
			bottom = max(bottom, imag(z))
		}
	}
	for i, c := range o.Curves {
		for j, z := range c {
			o.Curves[i][j] = (z - complex((left+right)/2, (top+bottom)/2)) / complex(max(right-left, bottom-top)/2, 0)
		}
	}
	return o
}

func (o Ornament) Draw(p *gopdf.GoPdf, x, y, r float64, ink rgb) {
	p.SetStrokeColor(ink.channels())
	p.SetLineWidth(max(.48, r*.008))
	for _, c := range o.Curves {
		for i, z := range c {
			c[i] = complex(x, y) + complex(r, 0)*z
		}
		p.Curve(real(c[0]), imag(c[0]), real(c[1]), imag(c[1]), real(c[2]), imag(c[2]), real(c[3]), imag(c[3]), "D")
	}
}

func (o Ornament) SvgPath() string {
	var b strings.Builder
	var last complex128
	for i, c := range o.Curves {
		if i == 0 || c[0] != last {
			fmt.Fprintf(&b, "M%.1f %.1f", real(c[0])*143, imag(c[0])*143)
		}
		b.WriteByte('C')
		for _, z := range c[1:] {
			fmt.Fprintf(&b, "%.1f %.1f ", real(z)*143, imag(z)*143)
		}
		last = c[3]
	}
	return b.String()
}
