package book

import (
	"github.com/signintech/gopdf"

	coverpkg "sourcebound/internal/cover"
)

// Keep the line breaks intentional on the two fixed-size letter pages.
func bookLetter(pdf *gopdf.GoPdf, bleed float64, orn coverpkg.Ornament, heading string, top float64, paragraphs [][]string, signature []string) error {
	pdf.AddPage()
	if err := pdf.SetCharSpacing(0); err != nil {
		return err
	}
	b := coverpkg.Binding{P: pdf}
	const ink = 0x222222
	const width = 404
	center := bleed + coverpkg.PageWidth/2
	orn.Draw(pdf, center, bleed+top, 26, ink)
	b.Text(center, bleed+top+70, width, 28, ink, true, heading)
	y := bleed + top + 118
	for _, paragraph := range paragraphs {
		for _, line := range paragraph {
			b.Text(center-width/2, y, width, 15, ink, false, line)
			y += 21
		}
		y += 12
	}
	for _, line := range signature {
		b.Text(-(center + width/2), y, width, 15, ink, false, line)
		y += 20
	}
	return b.Err
}

func addPublisherPreface(pdf *gopdf.GoPdf, bleed float64, orn coverpkg.Ornament) error {
	return bookLetter(pdf, bleed, orn, "A Note from the Publisher", 81, [][]string{
		{"Once a book is in your hands, you need no subscription, account,",
			"or continuing permission from its publisher to read it."},
		{"Software deserves that same freedom."},
		{"In 1995, MIT Press published Phil Zimmermann’s PGP Source",
			"Code and Internals. At a time when the United States restricted",
			"the export of encryption software, readers could hold the source",
			"code of Pretty Good Privacy in their hands and scan it back into",
			"a computer."},
		{"Three decades later, artificial intelligence brings us back to",
			"familiar questions. Who may publish software? Who may possess",
			"it? Who gets to decide?"},
		{"I founded Source Bound on the conviction that source code is",
			"a form of human expression. The freedom to publish it is worth",
			"defending. The knowledge required to build the future should",
			"remain available to anyone willing to learn."},
		{"This book puts that conviction into practice. Even if the original",
			"host disappears, you can scan the printed pages to reconstruct",
			"the source files and verify their contents."},
		{"Keep it. Study it. Pass it on."},
	}, []string{"Ryan Hollis", "Founder, Source Bound", "2026"})
}

func addFutureReader(pdf *gopdf.GoPdf, bleed float64, orn coverpkg.Ornament, year int) error {
	if err := bookLetter(pdf, bleed, orn, "To a Future Reader", 96, [][]string{
		{"If you are reading this long after the software contained in these",
			"pages has disappeared from its original home, then this book has",
			"served its purpose."},
		{"The machines on which it once ran may be obsolete. The",
			"organizations that maintained it may no longer exist. Even the",
			"language in which it was written may have fallen out of use."},
		{"Yet here remains a record of how something was built, available",
			"to anyone with the curiosity to understand it."},
		{"We hope you will find something worth preserving in these pages."},
		{"And, should you build something better, we hope you will leave",
			"a copy behind."},
	}, []string{"Source Bound"}); err != nil {
		return err
	}

	center := bleed + coverpkg.PageWidth/2
	pdf.SetStrokeColor(40, 84, 66)
	pdf.SetLineWidth(.75)
	pdf.Line(center-48, bleed+556, center+48, bleed+556)
	b := coverpkg.Binding{P: pdf}
	line := func(y float64, size int, text string) {
		b.Text(center, bleed+y, 440, size, 0x222222, true, text)
	}
	line(588, 14, "C O L O P H O N")
	line(614, 13, "Source Bound, an open-source publishing system, composed this volume")
	line(631, 13, "from digital source files and generated its ornaments, contents, and pagination.")
	line(648, 13, "Set in Liberation Serif, Go Regular, Go Italic, and Go Mono.")
	line(678, 13, "May the means of preservation remain as accessible as the knowledge preserved.")
	line(710, 12, "S O U R C E   B O U N D     ·     "+coverpkg.Roman(year))
	return b.Err
}
