package main

import (
	"fmt"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/signintech/gopdf"
)

type bookEntry struct {
	path  string
	start int
	pages int
	sha   [32]byte
}

type bookLine struct {
	x, y float64
	size int
	text string
}

const (
	bookLeft       = 64
	bookRight      = pageWidth - bookLeft
	bookTOCRows    = 21
	bookTOCRowStep = 26
)

func bookAnchor(page int) string {
	return "source-" + strconv.Itoa(page)
}

func humanTimestamp(t time.Time) string {
	return t.UTC().Format("Jan 2, 2006 at 3:04 PM UTC")
}

func addBookFrontMatter(pdf *gopdf.GoPdf, label func(float64, float64, int, string) error, edition repositoryEdition, contents []bookEntry, sourcePages, volume, volumes int, bleed float64, noticesPages int) (int, error) {
	writeLines := func(lines ...bookLine) error {
		for _, line := range lines {
			if err := label(line.x, line.y, line.size, line.text); err != nil {
				return err
			}
		}
		return nil
	}
	rule := func(y float64) {
		pdf.SetStrokeColor(40, 84, 66)
		pdf.SetLineWidth(1)
		pdf.Line(bookLeft+bleed, y+bleed, bookRight+bleed, y+bleed)
	}
	fit := func(text string, size int, width float64) (string, error) {
		if err := pdf.SetFont("Title", "", size); err != nil {
			return "", err
		}
		if err := pdf.SetCharSpacing(0); err != nil {
			return "", err
		}
		return fitBookLine(pdf, text, width)
	}

	baseFrontPages := bookFrontPages(len(contents))
	frontPages := baseFrontPages + noticesPages
	owner, name, _ := strings.Cut(edition.repository, "/")
	sourceLabel, branchLabel, shaLabel, dateLabel := "REPOSITORY", "BRANCH", "COMMIT SHA", "COMMIT DATE"
	commitURL := repositorySourceURL(edition.repository) + "/commit/" + edition.sha
	if archive, ok := zipSource(edition.repository); ok {
		u, _ := url.Parse(archive)
		owner, name = u.Host, path.Base(u.Path)
		sourceLabel, branchLabel, shaLabel, dateLabel = "SOURCE URL", "FORMAT", "ARCHIVE SHA-256", "FETCH DATE"
		commitURL = archive
	}
	pdf.SetInfo(gopdf.PdfInfo{Title: edition.repository, Subject: "Source edition at " + edition.sha})
	pdf.SetTextColor(40, 84, 66)
	rule(104)
	coverTitle, err := fit(name, 40, bookRight-bookLeft)
	if err != nil {
		return 0, err
	}
	branch, err := fit(edition.branch, 13, bookRight-bookLeft-128)
	if err != nil {
		return 0, err
	}
	if _, archive := zipSource(edition.repository); archive {
		branch = "ZIP archive"
	}
	editionLabel := "Repository source edition"
	if edition.mode == fullEdition {
		editionLabel = "Full repository edition"
	}
	if err := writeLines(
		bookLine{bookLeft, 92, 12, "SOURCEBOUND"},
		bookLine{bookLeft, 247, 20, owner + " /"},
		bookLine{bookLeft, 304, 40, coverTitle},
		bookLine{bookLeft, 346, 16, editionLabel},
		bookLine{bookLeft, 644, 13, branch + "  /  " + edition.committed.Format("Jan 2, 2006")},
	); err != nil {
		return 0, err
	}
	if volumes > 1 {
		if err := label(bookLeft, 590, 16, fmt.Sprintf("Volume %d of %d", volume, volumes)); err != nil {
			return 0, err
		}
	}
	if err := drawCoverArtwork(pdf, edition.artwork, bookLeft+bleed, 375+bleed, bookRight-bookLeft, 195); err != nil {
		return 0, err
	}
	rule(665)

	pdf.AddPage()
	pdf.SetTextColor(24, 40, 32)
	rule(120)
	repository, err := fit(strings.TrimPrefix(repositorySourceURL(edition.repository), "https://"), 13, bookRight-bookLeft)
	if err != nil {
		return 0, err
	}
	if err := writeLines(
		bookLine{bookLeft, 103, 34, "About this edition"},
		bookLine{bookLeft, 169, 10, sourceLabel},
		bookLine{bookLeft, 191, 13, repository},
		bookLine{bookLeft, 228, 10, branchLabel},
		bookLine{bookLeft, 250, 13, branch},
		bookLine{bookLeft, 287, 10, shaLabel},
		bookLine{bookLeft, 309, 10, edition.sha},
		bookLine{bookLeft, 346, 10, dateLabel},
		bookLine{bookLeft, 368, 13, humanTimestamp(edition.committed)},
		bookLine{bookLeft, 448, 16, "Recovering the source"},
		bookLine{bookLeft, 474, 11, fmt.Sprintf("Scan calibration page %d and the source pages at 300 DPI in grayscale.", frontPages)},
		bookLine{bookLeft, 492, 11, "Use the contents to group scans by file."},
		bookLine{bookLeft, 510, 11, "Recover each file with recover-book and its SHA-256 from the contents."},
		bookLine{bookLeft, 552, 11, fmt.Sprintf("%d text files across %d source pages", len(contents), sourcePages)},
		bookLine{bookRight - 12, 745, 10, "2"},
	); err != nil {
		return 0, err
	}
	if volumes > 1 {
		if err := label(bookLeft, 528, 11, "If a file spans volumes, scan its pages from every volume together."); err != nil {
			return 0, err
		}
	}
	if noticesPages > 0 {
		if err := label(bookLeft, 580, 11, "License and notice texts appear after this contents section."); err != nil {
			return 0, err
		}
	}
	if art := edition.artwork; art != nil {
		for _, line := range []bookLine{
			{bookLeft, 613, 10, "COVER ARTWORK"},
			{bookLeft, 634, 11, art.Title},
			{bookLeft, 653, 10, art.Artist + ", " + art.Date},
			{bookLeft, 672, 10, "National Gallery of Art, Index of American Design"},
			{bookLeft, 691, 9, "Public domain / " + art.Accession + " / NGA " + art.ID},
		} {
			text, err := fit(line.text, line.size, bookRight-bookLeft)
			if err != nil {
				return 0, err
			}
			if err := label(line.x, line.y, line.size, text); err != nil {
				return 0, err
			}
		}
		pdf.AddExternalLink(art.sourceURL(), bookLeft+bleed, 620+bleed, bookRight-bookLeft, 84)
	}
	pdf.AddExternalLink(commitURL, bookLeft+bleed, 296+bleed, bookRight-bookLeft, 16)

	for i, entry := range contents {
		row := i % bookTOCRows
		if row == 0 {
			pdf.AddPage()
			rule(120)
			heading := "Table of contents"
			if i > 0 {
				heading = "Table of contents (continued)"
			}
			if err := writeLines(
				bookLine{bookLeft, 103, 28, heading},
				bookLine{bookLeft, 143, 9, "PATH"},
				bookLine{bookRight - 58, 143, 9, "PAGE"},
				bookLine{bookRight - 18, 745, 10, strconv.Itoa(3 + i/bookTOCRows)},
			); err != nil {
				return 0, err
			}
		}
		y := float64(166 + row*bookTOCRowStep)
		name, err := fit(entry.path, 10, bookRight-bookLeft-70)
		if err != nil {
			return 0, err
		}
		first := frontPages + entry.start + 1
		pages := strconv.Itoa(first)
		if entry.pages > 1 {
			pages += "-" + strconv.Itoa(first+entry.pages-1)
		}
		if err := writeLines(
			bookLine{bookLeft, y, 10, name},
			bookLine{bookRight - 58, y, 10, pages},
			bookLine{bookLeft, y + 10, 8, fmt.Sprintf("%x", entry.sha)},
		); err != nil {
			return 0, err
		}
		pdf.AddInternalLink(bookAnchor(entry.start), bookLeft+bleed, y-13+bleed, bookRight-bookLeft, 17)
	}
	if noticesPages > 0 {
	}
	pdf.SetTextColor(0, 0, 0)
	return frontPages, nil
}

// Keep both the directory and filename visible for paths that exceed a row.
func fitBookLine(pdf *gopdf.GoPdf, value string, width float64) (string, error) {
	text := []rune(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(value, "?")))
	shortened := string(text)
	measured, err := pdf.MeasureTextWidth(shortened)
	if err != nil || measured <= width {
		return shortened, err
	}
	shortened = "..."
	for low, high := 1, len(text)-1; low <= high; {
		keep := (low + high) / 2
		start := (keep + 1) / 2
		candidate := string(text[:start]) + "..." + string(text[len(text)-(keep-start):])
		measured, err := pdf.MeasureTextWidth(candidate)
		if err != nil {
			return "", err
		}
		if measured <= width {
			shortened = candidate
			low = keep + 1
		} else {
			high = keep - 1
		}
	}
	return shortened, nil
}
