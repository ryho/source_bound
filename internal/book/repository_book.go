package book

import (
	"fmt"
	"net/url"
	"path"
	"sourcebound/assets"
	"strconv"
	"strings"
	"time"

	"github.com/signintech/gopdf"
	"golang.org/x/image/font/gofont/goitalic"

	coverpkg "sourcebound/internal/cover"
	editionpkg "sourcebound/internal/edition"
	licensepkg "sourcebound/internal/license"
	sourcepkg "sourcebound/internal/source"
)

type BookEntry struct {
	Path  string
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
	bookRight = coverpkg.PageWidth - bookLeft
)

func bookAnchor(page int) string {
	return "source-" + strconv.Itoa(page)
}

func HumanTimestamp(t time.Time) string {
	return t.UTC().Format("Jan 2, 2006 at 3:04 PM UTC")
}

func noticesAfter(contents []BookEntry) int {
	if len(contents) > 0 && path.Dir(contents[0].Path) == "." {
		if license, _ := licensepkg.LegalFile(contents[0].Path); license {
			return contents[0].pages
		}
	}
	return 0
}

func addBookFrontMatter(pdf *gopdf.GoPdf, label func(float64, float64, int, string) error, edition sourcepkg.RepositoryEdition, grid func(int, string) error, contents []BookEntry, sourcePages []sourcePage, volume, volumes int, bleed float64, noticesPages int) (int, error) {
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
		return coverpkg.FitBookLine(pdf, text, width)
	}

	frontPages := bookFrontPagesForRows(bookContentsRowCount(contents))
	owner, name, _ := strings.Cut(edition.Repository, "/")
	sourceLabel, branchLabel, shaLabel, dateLabel := "REPOSITORY", "BRANCH", "COMMIT SHA", "COMMIT DATE"
	commitURL := sourcepkg.RepositorySourceURL(edition.Repository) + "/commit/" + edition.Sha
	if archive, ok := sourcepkg.ZipSource(edition.Repository); ok {
		u, _ := url.Parse(archive)
		owner, name = u.Host, path.Base(u.Path)
		sourceLabel, branchLabel, shaLabel, dateLabel = "SOURCE URL", "FORMAT", "ARCHIVE SHA-256", "FETCH DATE"
		commitURL = archive
	}
	bookTitle := edition.Repository
	if edition.BookTitle != "" {
		bookTitle = edition.BookTitle
		name = bookTitle
	}
	pdf.SetInfo(gopdf.PdfInfo{Title: bookTitle, Subject: "Source edition at " + edition.Sha})
	branch, err := fit(edition.Branch, 13, bookRight-bookLeft-128)
	if err != nil {
		return 0, err
	}
	if _, archive := sourcepkg.ZipSource(edition.Repository); archive {
		branch = "ZIP archive"
	}
	editionLabel := "Repository source edition"
	if edition.Mode == editionpkg.FullEdition {
		editionLabel = "Full repository edition"
	}
	orn := coverpkg.MakeOrnament(edition.Repository, edition.Sha, volume)
	if err := pdf.AddTTFFontData("Library", assets.LibrarySerif); err != nil {
		return 0, err
	}
	title := coverpkg.Binding{P: pdf}
	center := func(y float64, z int, s string) {
		title.Text(bleed+coverpkg.PageWidth/2, bleed+y, bookRight-bookLeft, z, 0x222222, true, s)
	}
	center(84, 14, "S O U R C E   B O U N D")
	rule(106)
	center(173, 19, owner+"  /")
	center(233, 54, name)
	center(274, 17, editionLabel)
	if volumes > 1 {
		center(304, 15, "Volume "+coverpkg.Roman(volume)+" of "+coverpkg.Roman(volumes))
	}
	orn.Draw(pdf, bleed+coverpkg.PageWidth/2, bleed+451, 108, 0x222222)
	center(607, 19, orn.Name)
	center(634, 13, orn.Description)
	rule(694)
	center(726, 15, branch+"  /  "+edition.Committed.Format("Jan 2, 2006"))
	if title.Err != nil {
		return 0, title.Err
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
	pdf.SetXY(bleed+(coverpkg.PageWidth-width)/2, bleed+670)
	if err := pdf.Text(epigraph); err != nil {
		return 0, err
	}

	pdf.AddPage()
	pdf.SetTextColor(24, 40, 32)
	sourceHeading := "Repository details"
	if _, ok := sourcepkg.ZipSource(edition.Repository); ok {
		sourceHeading = "Archive details"
	}
	const valueX = bookLeft + 112
	rule(120)
	repositoryURL := sourcepkg.RepositorySourceURL(edition.Repository)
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
		bookLine{valueX, 218, 10, edition.Sha},
		bookLine{bookLeft, 240, 10, dateLabel},
		bookLine{valueX, 240, 12, HumanTimestamp(edition.Committed)},
		bookLine{bookLeft, 458, 17, "Publication details"},
		bookLine{bookLeft, 481, 10, "AUTHORS"},
		bookLine{valueX, 481, 11, "The contributors to this project."},
		bookLine{bookLeft, 501, 10, "PUBLISHER"},
		bookLine{valueX, 501, 11, "Prepared independently by Source Bound on " + edition.Generated.UTC().Format("January 2, 2006") + "."},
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
		bookLine{bookLeft, 356, 11, fmt.Sprintf("1. Scan calibration page %d, contents, and source pages at 300 DPI in grayscale.", BookCalibrationPage)},
		bookLine{bookLeft, 376, 11, "2. Put the calibration scan first, then contents pages in printed order."},
		bookLine{bookLeft, 396, 11, "3. Restore files and verify their checksums at usesourcebound.com/book-recovery."},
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
	rule(615)
	if err := writeLines(bookLine{bookLeft, 641, 17, "Cover ornament"}, bookLine{bookLeft, 669, 12, orn.Name}, bookLine{bookLeft, 689, 11, "The source address, revision and volume number determine the pattern."}); err != nil {
		return 0, err
	}
	pdf.AddExternalLink("https://usesourcebound.com/book-recovery", bookLeft+bleed, 384+bleed, bookRight-bookLeft, 16)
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
	if err := grid(bookBodyTop, Alphabet); err != nil {
		return 0, err
	}
	var rows []string
	anchors := make(map[int]int, len(contents))
	for _, entry := range contents {
		anchors[len(rows)] = entry.start
		rows = append(rows, bookPathRows(entry.Path)...)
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
			if err := label(bookRight-18, 745, 10, strconv.Itoa(BookCalibrationPage+1+i/bookContentsRows)); err != nil {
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
