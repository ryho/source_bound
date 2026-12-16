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
	bookLeft  = 64
	bookRight = pageWidth - bookLeft
)

func bookAnchor(page int) string {
	return "source-" + strconv.Itoa(page)
}

func humanTimestamp(t time.Time) string {
	return t.UTC().Format("Jan 2, 2006 at 3:04 PM UTC")
}

func addBookFrontMatter(pdf *gopdf.GoPdf, label func(float64, float64, int, string) error, edition repositoryEdition, grid func(int, string) error, contents []bookEntry, sourcePages []sourcePage, volume, volumes int, bleed float64, noticesPages int) (int, error) {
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

	baseFrontPages := bookFrontPagesForRows(bookContentsRowCount(contents))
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
	repositoryURL := repositorySourceURL(edition.repository)
	repository, err := fit(strings.TrimPrefix(repositoryURL, "https://"), 13, bookRight-bookLeft)
	if err != nil {
		return 0, err
	}
	rule(378)
	rule(499)
	if err := writeLines(
		bookLine{bookLeft, 103, 34, "About this edition"},
		bookLine{bookLeft, 163, 10, sourceLabel},
		bookLine{bookLeft, 184, 13, repository},
		bookLine{bookLeft, 220, 10, branchLabel},
		bookLine{bookLeft, 241, 13, branch},
		bookLine{bookLeft, 277, 10, shaLabel},
		bookLine{bookLeft, 298, 11, edition.sha},
		bookLine{bookLeft, 334, 10, dateLabel},
		bookLine{bookLeft, 355, 13, humanTimestamp(edition.committed)},
		bookLine{bookLeft, 403, 17, "Made with Source Bound"},
		bookLine{bookLeft, 430, 12, "Created by Ryan Hollis"},
		bookLine{bookLeft, 451, 11, "usesourcebound.com"},
		bookLine{bookLeft, 472, 11, "github.com/ryho/source_bound"},
		bookLine{bookLeft, 522, 17, "Recovering the source"},
		bookLine{bookLeft, 550, 11, "Scan calibration page 3, contents, and source pages at 300 DPI in grayscale."},
		bookLine{bookLeft, 569, 11, "Put the calibration scan first, then contents pages in printed order."},
		bookLine{bookLeft, 588, 11, "Use recover-book --zip to restore files and verify their checksums."},
		bookLine{bookLeft, 629, 11, fmt.Sprintf("%d text files · %d source pages", len(contents), len(sourcePages))},
		bookLine{bookRight - 12, 745, 10, "2"},
	); err != nil {
		return 0, err
	}
	if volumes > 1 {
		if err := label(bookLeft, 608, 11, "For files spanning volumes, scan their pages from every volume."); err != nil {
			return 0, err
		}
	}
	if noticesPages > 0 {
		if err := label(bookLeft, 649, 10, "License and notice texts follow the contents section."); err != nil {
			return 0, err
		}
	}
	if art := edition.artwork; art != nil {
		artLines := []bookLine{
			{bookLeft, 687, 10, "COVER ARTWORK"},
			{bookLeft, 704, 11, art.Title},
			{bookLeft, 721, 10, art.Artist + ", " + art.Date},
			{bookLeft, 738, 9, "National Gallery of Art · Index of American Design · Public domain · " + art.Accession + " · NGA " + art.ID},
		}
		for _, line := range artLines {
			text, err := fit(line.text, line.size, bookRight-bookLeft)
			if err != nil {
				return 0, err
			}
			if err := label(line.x, line.y, line.size, text); err != nil {
				return 0, err
			}
		}
		pdf.AddExternalLink(art.sourceURL(), bookLeft+bleed, 677+bleed, bookRight-bookLeft, 68)
	}
	pdf.AddExternalLink(repositoryURL, bookLeft+bleed, 169+bleed, bookRight-bookLeft, 18)
	pdf.AddExternalLink(commitURL, bookLeft+bleed, 283+bleed, bookRight-bookLeft, 16)
	pdf.AddExternalLink("https://usesourcebound.com", bookLeft+bleed, 436+bleed, bookRight-bookLeft, 18)
	pdf.AddExternalLink("https://github.com/ryho/source_bound", bookLeft+bleed, 457+bleed, bookRight-bookLeft, 18)

	pdf.AddPage()
	if err := label(bookGridLeft, 66, 22, "Scan calibration"); err != nil {
		return 0, err
	}
	if err := grid(bookHeaderTop, "SB3 CALIBRATION"); err != nil {
		return 0, err
	}
	if err := grid(bookBodyTop, alphabet); err != nil {
		return 0, err
	}
	var rows []string
	anchors := make(map[int]int, len(contents))
	for _, entry := range contents {
		anchors[len(rows)] = entry.start
		rows = append(rows, bookPathRows(entry.path)...)
		first := frontPages + entry.start + 1
		pageRange := strconv.Itoa(first)
		if entry.pages > 1 {
			pageRange += "-" + strconv.Itoa(first+entry.pages-1)
		}
		rows = append(rows, fmt.Sprintf("H %d %x %s", sourcePages[entry.start].fileID, entry.sha, pageRange))
	}
	for i, row := range rows {
		line := i % bookContentsRows
		if line == 0 {
			pdf.AddPage()
			if err := label(bookGridLeft, 66, 22, "Table of contents"); err != nil {
				return 0, err
			}
			if err := grid(bookHeaderTop, bookContentsHeader); err != nil {
				return 0, err
			}
			if err := label(bookGridLeft, 110, 9, "P  File path     H  File ID, SHA-256, and page range"); err != nil {
				return 0, err
			}
			if err := label(bookRight-18, 745, 10, strconv.Itoa(4+i/bookContentsRows)); err != nil {
				return 0, err
			}
		}
		top := bookContentsTop + line*bookRowHeight
		if err := grid(top, row); err != nil {
			return 0, err
		}
		if start, ok := anchors[i]; ok {
			pdf.AddInternalLink(bookAnchor(start), bookGridLeft+bleed, float64(top)+bleed, bookRight-bookGridLeft, bookRowHeight)
		}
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
