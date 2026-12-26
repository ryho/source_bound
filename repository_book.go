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
	"golang.org/x/image/font/gofont/goitalic"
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

func noticesAfter(contents []bookEntry) int {
	if len(contents) > 0 && path.Dir(contents[0].path) == "." {
		if license, _ := legalFile(contents[0].path); license {
			return contents[0].pages
		}
	}
	return 0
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

	frontPages := bookFrontPagesForRows(bookContentsRowCount(contents))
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
	orn := makeOrnament(edition.repository, edition.sha, volume)
	if err := pdf.AddTTFFontData("Library", librarySerif); err != nil {
		return 0, err
	}
	title := binding{p: pdf}
	center := func(y float64, z int, s string) {
		title.text(bleed+pageWidth/2, bleed+y, bookRight-bookLeft, z, 0x222222, true, s)
	}
	center(84, 14, "S O U R C E   B O U N D")
	rule(106)
	center(173, 19, owner+"  /")
	center(233, 54, name)
	center(274, 17, editionLabel)
	if volumes > 1 {
		center(304, 15, "Volume "+roman(volume)+" of "+roman(volumes))
	}
	if edition.artwork == nil {
		orn.draw(pdf, bleed+pageWidth/2, bleed+451, 108, 0x222222)
		center(607, 19, orn.name)
		center(634, 13, orn.description)
	} else if err := drawCoverArtwork(pdf, edition.artwork, bookLeft+bleed, 351+bleed, bookRight-bookLeft, 242); err != nil {
		return 0, err
	}
	rule(694)
	center(726, 15, branch+"  /  "+edition.committed.Format("Jan 2, 2006"))
	if title.err != nil {
		return 0, title.err
	}

	const epigraph = "No permission is required to turn the page."
	if err := pdf.AddTTFFontData("GoItalic", goitalic.TTF); err != nil {
		return 0, err
	}
	if err := pdf.SetFont("GoItalic", "", 13); err != nil {
		return 0, err
	}
	width, err := pdf.MeasureTextWidth(epigraph)
	if err != nil {
		return 0, err
	}
	pdf.SetXY(bleed+(pageWidth-width)/2, bleed+670)
	if err := pdf.Text(epigraph); err != nil {
		return 0, err
	}

	pdf.AddPage()
	pdf.SetTextColor(24, 40, 32)
	sourceHeading := "Repository details"
	if _, ok := zipSource(edition.repository); ok {
		sourceHeading = "Archive details"
	}
	const valueX = bookLeft + 112
	rule(120)
	repositoryURL := repositorySourceURL(edition.repository)
	repository, err := fit(strings.TrimPrefix(repositoryURL, "https://"), 12, bookRight-valueX)
	if err != nil {
		return 0, err
	}
	countLabel := func(n int, noun string) string {
		if n != 1 {
			noun += "s"
		}
		return strconv.Itoa(n) + " " + noun
	}
	rule(302)
	rule(432)
	if err := writeLines(
		bookLine{bookLeft, 103, 34, "About this edition"},
		bookLine{bookLeft, 146, 17, sourceHeading},
		bookLine{bookLeft, 174, 10, sourceLabel},
		bookLine{valueX, 174, 12, repository},
		bookLine{bookLeft, 196, 10, branchLabel},
		bookLine{valueX, 196, 12, branch},
		bookLine{bookLeft, 218, 10, shaLabel},
		bookLine{valueX, 218, 10, edition.sha},
		bookLine{bookLeft, 240, 10, dateLabel},
		bookLine{valueX, 240, 12, humanTimestamp(edition.committed)},
		bookLine{bookLeft, 458, 17, "Publication details"},
		bookLine{bookLeft, 481, 10, "AUTHORS"},
		bookLine{valueX, 481, 11, "The contributors to this project."},
		bookLine{bookLeft, 501, 10, "PUBLISHER"},
		bookLine{valueX, 501, 11, "Prepared independently by Source Bound on " + edition.generated.UTC().Format("January 2, 2006") + "."},
		bookLine{bookLeft, 521, 10, "COPYRIGHT"},
		bookLine{valueX, 521, 11, "Copyright remains with the respective rights holders."},
		bookLine{valueX, 536, 11, "The original license terms apply to the material reproduced here."},
		bookLine{bookLeft, 561, 10, "ISBN"},
		bookLine{valueX, 561, 11, "None assigned. The hash above identifies the original source."},
		bookLine{bookLeft, 581, 10, "PRODUCTION"},
		bookLine{valueX, 581, 11, "Typeset automatically with Source Bound, created by Ryan Hollis."},
		bookLine{valueX, 597, 10, "usesourcebound.com"},
		bookLine{valueX + 120, 597, 10, "github.com/ryho/source_bound"},
		bookLine{bookLeft, 328, 17, "Recovering the source"},
		bookLine{bookLeft, 356, 11, fmt.Sprintf("1. Scan calibration page %d, contents, and source pages at 300 DPI in grayscale.", bookCalibrationPage)},
		bookLine{bookLeft, 376, 11, "2. Put the calibration scan first, then contents pages in printed order."},
		bookLine{bookLeft, 396, 11, "3. Use recover-book --zip to restore files and verify their checksums."},
		bookLine{bookLeft, 267, 11, countLabel(len(contents), "text file") + " · " + countLabel(len(sourcePages), "source page")},
		bookLine{bookRight - 12, 745, 10, "2"},
	); err != nil {
		return 0, err
	}
	if volumes > 1 {
		if err := label(bookLeft, 416, 11, "For files spanning volumes, scan their pages from every volume."); err != nil {
			return 0, err
		}
	}
	if noticesPages > 0 {
		if err := label(bookLeft, 288, 10, fmt.Sprintf("License and notices begin on page %d.", frontPages+noticesAfter(contents)+1)); err != nil {
			return 0, err
		}
	}
	if art := edition.artwork; art == nil {
		rule(615)
		if err := writeLines(bookLine{bookLeft, 641, 17, "Cover ornament"}, bookLine{bookLeft, 669, 12, orn.name}, bookLine{bookLeft, 689, 11, "The source address, revision and volume number determine the pattern."}); err != nil {
			return 0, err
		}
	} else {
		rule(615)
		artLines := []bookLine{
			{bookLeft, 641, 17, "Cover artwork"},
			{bookLeft, 669, 12, art.Title},
			{bookLeft, 689, 10, art.Artist + ", " + art.Date},
			{bookLeft, 709, 9, "National Gallery of Art · Index of American Design · Public domain · " + art.Accession + " · NGA " + art.ID},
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
		pdf.AddExternalLink(art.sourceURL(), bookLeft+bleed, 655+bleed, bookRight-bookLeft, 58)
	}
	pdf.AddExternalLink(repositoryURL, valueX+bleed, 161+bleed, bookRight-valueX, 18)
	pdf.AddExternalLink(commitURL, valueX+bleed, 206+bleed, bookRight-valueX, 16)
	pdf.AddExternalLink("https://usesourcebound.com", valueX+bleed, 585+bleed, 105, 15)
	pdf.AddExternalLink("https://github.com/ryho/source_bound", valueX+120+bleed, 585+bleed, 155, 15)

	if err := addPublisherPreface(pdf, bleed, orn); err != nil {
		return 0, err
	}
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
		if entry.start >= noticesAfter(contents) {
			first += noticesPages
		}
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
			if err := label(bookRight-18, 745, 10, strconv.Itoa(bookCalibrationPage+1+i/bookContentsRows)); err != nil {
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
