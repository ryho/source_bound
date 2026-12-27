package cover

import (
	"crypto/sha256"
	"fmt"
	"math"
	"net/url"
	"path"
	"strings"

	"github.com/signintech/gopdf"

	"sourcebound/assets"
	sourcepkg "sourcebound/internal/source"
)

type rgb uint32

func (c rgb) channels() (byte, byte, byte) { return byte(c >> 16), byte(c >> 8), byte(c) }

const DefaultCoverColor = "forest"

const gold rgb = 0xdabe79

const ivory rgb = 0xf9edd2

var CoverColors = map[string]rgb{
	"forest": 0x103c33, "burgundy": 0x521f2b, "midnight": 0x14263f, "charcoal": 0x252525,
	"teal": 0x192e36, "aubergine": 0x38263c, "espresso": 0x392a23, "olive": 0x343c24,
}

// Keep this order stable. The project selects a color independently of
// the revision and volume used for the ornament.
func ProjectCoverColor(project string) string {
	colors := [...]string{"forest", "burgundy", "midnight", "charcoal", "teal", "aubergine", "espresso", "olive"}
	if !sourcepkg.IsZipSource(project) {
		project = strings.ToLower(project)
	}
	digest := sha256.Sum256([]byte(project))
	return colors[int(digest[0])%len(colors)]
}

func Roman(n int) string {
	var s strings.Builder
	for i, v := range []int{1000, 900, 500, 400, 100, 90, 50, 40, 10, 9, 5, 4, 1} {
		for n >= v {
			s.WriteString([]string{"M", "CM", "D", "CD", "C", "XC", "L", "XL", "X", "IX", "V", "IV", "I"}[i])
			n -= v
		}
	}
	return s.String()
}

type Binding struct {
	P   *gopdf.GoPdf
	Err error
}

// A negative x right-aligns the line. A centered line shrinks to its available width.
func (b *Binding) Text(x, y, width float64, size int, color rgb, center bool, s string) {
	if b.Err != nil || s == "" {
		return
	}
	p := b.P
	var w float64
	for {
		if b.Err = p.SetFont("Library", "", size); b.Err != nil {
			return
		}
		if w, b.Err = p.MeasureTextWidth(s); b.Err != nil {
			return
		}
		if w <= width {
			break
		}
		if size <= 11 {
			if s, b.Err = FitBookLine(p, s, width); b.Err != nil {
				return
			}
			if w, b.Err = p.MeasureTextWidth(s); b.Err != nil {
				return
			}
			break
		}
		size--
	}
	if center {
		x -= w / 2
	} else if x < 0 {
		x = -x - w
	}
	p.SetTextColor(color.channels())
	p.SetXY(x, y)
	b.Err = p.Text(s)
}

func (b *Binding) frame(x, y float64) {
	b.keyFrame(x+PageWidth/2, y+PageHeight/2, PageWidth-70, PageHeight-70, 1)
}

// keyFrame draws the same stepped corners on the boards and the rotated spine.
// Scale only the corner details, keeping the long rules aligned with the boards.
func (b *Binding) keyFrame(x, y, width, height, scale float64) {
	halfW, halfH := width/(2*scale), height/(2*scale)
	p := b.P
	p.SetStrokeColor(gold.channels())
	p.SetFillColor(gold.channels())
	p.SetLineWidth(max(.75, 1.35*scale))
	// Mirror a stepped key around each corner, with diamonds on either side.
	for _, sx := range []float64{-1, 1} {
		for _, sy := range []float64{-1, 1} {
			point := func(u, v float64) gopdf.Point {
				return gopdf.Point{X: x + sx*(u-halfW)*scale, Y: y + sy*(v-halfH)*scale}
			}
			line := func(u, v, w, h float64) { a, c := point(u, v), point(w, h); p.Line(a.X, a.Y, c.X, c.Y) }
			diamond := func(u, r float64) {
				p.Polygon([]gopdf.Point{point(u-r, u), point(u, u-r), point(u+r, u), point(u, u+r)}, "F")
			}
			for _, d := range []float64{0, 5} {
				a, k := 48+d, 17+d
				line(halfW, d, a, d)
				line(a, d, a, k)
				line(a, k, k, k)
				line(k, k, k, a)
				line(k, a, d, a)
				line(d, a, d, halfH)
			}
			diamond(7, 6)
			diamond(39, 3)
			line(30, 48, 30, 30)
			line(30, 30, 48, 30)
		}
	}
}

func CoverNames(repo string) (string, string) {
	if archive, ok := sourcepkg.ZipSource(repo); ok {
		u, _ := url.Parse(archive)
		return u.Host, path.Base(u.Path)
	}
	owner, name, _ := strings.Cut(repo, "/")
	return owner, name
}

func libraryCover(e sourcepkg.RepositoryEdition, n, total, pages int) ([]byte, error) {
	size := paperbackCoverSize(pages)
	p := new(gopdf.GoPdf)
	p.Start(gopdf.Config{PageSize: size})
	p.AddPage()
	if err := p.AddTTFFontData("Library", assets.LibrarySerif); err != nil {
		return nil, err
	}
	color := e.CoverColor
	if color == "" {
		color = DefaultCoverColor
	}
	p.SetFillColor(CoverColors[color].channels())
	p.RectFromUpperLeftWithStyle(0, 0, size.W, size.H, "F")
	b := Binding{P: p}
	front := size.W - PaperbackBleed - PageWidth
	b.frame(front, PaperbackBleed)
	b.frame(PaperbackBleed, PaperbackBleed)
	o := MakeOrnament(e.Repository, e.Sha, n)
	owner, name := CoverNames(e.Repository)
	if e.BookTitle != "" {
		name = e.BookTitle
	}
	center := func(x, y float64, z int, c rgb, s string) { b.Text(x+306, y+PaperbackBleed, 480, z, c, true, s) }
	f := func(y float64, z int, c rgb, s string) { center(front, y, z, c, s) }
	f(99, 17, gold, "S O U R C E   B O U N D")
	o.Draw(p, front+306, PaperbackBleed+291, 143, gold)
	f(493, 22, gold, owner+"  /")
	// Split unusually long project names once before reducing the font further.
	if err := p.SetFont("Library", "", 32); err != nil {
		return nil, err
	}
	w, err := p.MeasureTextWidth(name)
	if err != nil {
		return nil, err
	}
	if w > 480 {
		letters := []rune(name)
		half := len(letters) / 2
		f(539, 36, ivory, string(letters[:half]))
		f(580, 36, ivory, string(letters[half:]))
	} else {
		f(566, 72, ivory, name)
	}
	if total > 1 {
		f(625, 21, ivory, "Volume "+Roman(n))
	}
	if !e.Committed.IsZero() {
		f(703, 16, gold, strings.ToUpper(e.Committed.UTC().Format("January 2006")))
	}
	back := func(y float64, z int, c rgb, s string) { center(PaperbackBleed, y, z, c, s) }
	o.Draw(p, PaperbackBleed+306, PaperbackBleed+145, 65, gold)
	back(243, 17, gold, o.Name)
	back(294, 23, ivory, "Software deserves the freedom of the printed word.")
	back(331, 18, ivory, "This volume preserves source code in a form you can read,")
	back(354, 18, ivory, "own, and pass from one person to another.")
	back(389, 18, gold, "No account. No registration. No remote revocation.")
	back(435, 17, ivory, "Scan the calibration, contents, and source pages to recover")
	back(457, 17, ivory, "the original files and verify their checksums.")
	back(483, 16, gold, "usesourcebound.com/book-recovery")
	back(520, 18, ivory, sourcepkg.RepositorySourceURL(e.Repository))
	digest, date := "Commit ", "Committed "
	if sourcepkg.IsZipSource(e.Repository) {
		digest, date = "SHA-256 ", "Captured "
	}
	back(550, 15, ivory, digest+e.Sha)
	if !e.Committed.IsZero() {
		back(580, 16, ivory, date+e.Committed.UTC().Format("January 2, 2006"))
	}
	count := fmt.Sprintf("%d pages", pages)
	if total > 1 {
		count = "Volume " + Roman(n) + " of " + Roman(total) + "   ·   " + count
	}
	back(610, 16, ivory, count)
	back(704, 15, gold, "S O U R C E   B O U N D")
	b.spine(size, size.W-2*(PageWidth+PaperbackBleed), pages, e.Repository, n, total, e.BookTitle)
	if b.Err != nil {
		return nil, b.Err
	}
	return p.GetBytesPdfReturnErr()
}

func (b *Binding) spine(size gopdf.Rect, width float64, pages int, repo string, n, total int, title string) {
	if pages <= 80 || width < 26 {
		return
	}
	owner, name := CoverNames(repo)
	if title != "" {
		name = title
	}
	p := b.P
	x, y := size.W/2, size.H/2
	p.Rotate(-90, x, y)
	defer p.RotateReset()
	// Keep ten points clear on each side and leave space after the inner step.
	if width >= 56 {
		scale := min(.62, (width-20)/120)
		b.keyFrame(x, y, 722, width-20, scale)
	} else if width >= 48 {
		p.SetStrokeColor(gold.channels())
		p.SetLineWidth(1)
		p.RectFromUpperLeft(x-361, y-width/2+10, 722, width-20)
		p.RectFromUpperLeft(x-358, y-width/2+13, 716, width-26)
	}
	z := min(18, int(math.Floor(width-18)))
	baseline := y + float64(z)*.32
	b.Text(x-334, baseline, 112, z, gold, false, "Source Bound")
	b.Text(x, baseline, 386, z, gold, true, owner+" / "+name)
	if total > 1 {
		b.Text(-(x + 334), baseline, 89, z, gold, false, "Vol. "+Roman(n))
	}
	if width >= 56 {
		// A small radial mark remains legible at binding scale.
		cx := x - 208
		p.SetLineWidth(.7)
		p.SetStrokeColor(gold.channels())
		for i := range 12 {
			z := polar(8, turn*float64(i)/24)
			p.Line(cx-real(z), y-imag(z), cx+real(z), y+imag(z))
		}
	}
}
