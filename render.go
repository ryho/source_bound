package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/signintech/gopdf"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
)

type sourcePage struct {
	rows                []string
	newlines            uint64 // Bit i marks an original LF after printed row i.
	data                []byte
	title               string
	fileID, part, parts int
}

type sourceFile struct {
	name string
	data []byte
}

func paginate(data []byte, pageLimit, rowLimit, widthLimit int) ([]sourcePage, bool) {
	if pageLimit == 0 {
		return nil, false
	}
	var pages []sourcePage
	var page sourcePage
	start, offset := 0, 0
	remaining := data
	for {
		line, rest, hasLF := bytes.Cut(remaining, []byte{'\n'})
		for {
			if len(page.rows) == rowLimit {
				page.data = data[start:offset]
				pages = append(pages, page)
				if len(pages) == pageLimit {
					return nil, false
				}
				page = sourcePage{}
				start = offset
			}
			n := textRowLength(line, widthLimit)
			page.rows = append(page.rows, encodeLine(line[:n]))
			offset += n
			if n == len(line) {
				if hasLF {
					page.newlines |= 1 << (len(page.rows) - 1)
					offset++
				}
				break
			}
			line = line[n:]
		}
		if len(rest) == 0 {
			break
		}
		remaining = rest
	}
	page.data = data[start:offset]
	return append(pages, page), true
}

func renderFiles(files []sourceFile, edition *repositoryEdition) ([]byte, error) {
	pages, contents, err := paginateFiles(files)
	if err != nil {
		return nil, err
	}
	return renderPages(pages, contents, edition, 0, 0, 0, 0, nil)
}

func paginateFiles(files []sourceFile) ([]sourcePage, []bookEntry, error) {
	var pages []sourcePage
	var contents []bookEntry
	files = bookFileOrder(files)
	for _, file := range files {
		filePages, ok := paginate(file.data, maxRepositoryPages-len(pages), bookRows, bookColumns)
		if !ok {
			return nil, nil, fmt.Errorf("source exceeds the %d-page limit after wrapping", maxRepositoryPages)
		}
		for i := range filePages {
			filePages[i].title = file.name
			filePages[i].fileID, filePages[i].part, filePages[i].parts = len(contents)+1, i+1, len(filePages)
		}
		contents = append(contents, bookEntry{file.name, len(pages), len(filePages), sha256.Sum256(file.data)})
		pages = append(pages, filePages...)
	}
	return pages, contents, nil
}

func renderPages(pages []sourcePage, contents []bookEntry, edition *repositoryEdition, volume, volumes, padding int, bleed float64, appendix [][]string) ([]byte, error) {
	var pdf gopdf.GoPdf
	pdf.Start(gopdf.Config{PageSize: gopdf.Rect{W: pageWidth + 2*bleed, H: pageHeight + 2*bleed}})
	pdf.AddPage()
	if err := pdf.AddTTFFontData("Title", goregular.TTF); err != nil {
		return nil, err
	}
	if err := pdf.AddTTFFontData("Listing", gomono.TTF); err != nil {
		return nil, err
	}
	if err := pdf.SetFont("Listing", "", 8); err != nil {
		return nil, err
	}
	bookGlyphWidth, err := pdf.MeasureTextWidth("0")
	if err != nil {
		return nil, err
	}
	bookGrid := func(top int, text string) error {
		if text == "" {
			return nil
		}
		if err := pdf.SetFont("Listing", "", 8); err != nil {
			return err
		}
		if err := pdf.SetCharSpacing(bookCellPixels/float64(pixelsPerPoint) - bookGlyphWidth); err != nil {
			return err
		}
		pdf.SetXY(bleed+bookGridLeft+(bookCellPixels/float64(pixelsPerPoint)-bookGlyphWidth)/2, bleed+float64(top+8))
		return pdf.Text(text)
	}
	label := func(x, baseline float64, size int, text string) error {
		if err := pdf.SetFont("Title", "", size); err != nil {
			return err
		}
		if err := pdf.SetCharSpacing(0); err != nil {
			return err
		}
		pdf.SetXY(x+bleed, baseline+bleed)
		return pdf.Text(text)
	}
	if edition.generated.IsZero() {
		copyEdition := *edition
		copyEdition.generated = time.Now().UTC()
		edition = &copyEdition
	}
	var frontPages int
	frontPages, err = addBookFrontMatter(&pdf, label, *edition, bookGrid, contents, pages, volume, volumes, bleed, len(appendix))
	if err != nil {
		return nil, err
	}
	totalPages := frontPages + len(pages) + len(appendix) + padding + bookClosingPages
	split := noticesAfter(contents)
	for i := 0; i <= len(pages); i++ {
		if i == split {
			for i, rows := range appendix {
				pdf.AddPage()
				title := "License and notices"
				if i > 0 {
					title += " (continued)"
				}
				if err := label(bookGridLeft, 66, 22, title); err != nil {
					return nil, err
				}
				if err := label(510, 745, 9, fmt.Sprintf("%d / %d", frontPages+split+i+1, totalPages)); err != nil {
					return nil, err
				}
				if err := pdf.SetFont("Listing", "", 9); err != nil {
					return nil, err
				}
				for j, row := range rows {
					if row != "" {
						pdf.SetXY(bookGridLeft+bleed, 104+float64(j)*13+bleed)
						if err := pdf.Text(row); err != nil {
							return nil, err
						}
					}
				}
			}
		}
		if i == len(pages) {
			break
		}
		page := pages[i]

		pdf.AddPage()
		pdf.SetXY(bookGridLeft+bleed, 36+bleed)
		pdf.SetAnchor(bookAnchor(i))
		comment := commentForFile(page.title)
		number := frontPages + i + 1
		if i >= split {
			number += len(appendix)
		}
		pageNumber := fmt.Sprintf("%d / %d", number, totalPages)
		if comment.close != "" {
			pageNumber += " " + comment.close
		}
		const right = pageWidth - bookGridLeft
		const baseline = 39
		const size = 11
		if err := pdf.SetFont("Title", "", size); err != nil {
			return nil, err
		}
		if err := pdf.SetCharSpacing(0); err != nil {
			return nil, err
		}
		numberWidth, err := pdf.MeasureTextWidth(pageNumber)
		if err != nil {
			return nil, err
		}
		commentWidth, err := pdf.MeasureTextWidth(comment.open + " ")
		if err != nil {
			return nil, err
		}
		numberX := right - numberWidth
		name, err := fitBookLine(&pdf, page.title, numberX-bookGridLeft-commentWidth-16)
		if err != nil {
			return nil, err
		}
		if err := label(bookGridLeft, baseline, size, comment.open+" "+comment.escape(name)); err != nil {
			return nil, err
		}
		if err := label(numberX, baseline, size, pageNumber); err != nil {
			return nil, err
		}
		header := fmt.Sprintf("SB3 %d %d %d %d %x", page.fileID, page.part, page.parts, len(page.rows), page.newlines)
		if err := bookGrid(bookHeaderTop, comment.wrap(header)); err != nil {
			return nil, err
		}
		for j, row := range page.rows {
			if err := bookGrid(bookBodyTop+j*bookRowHeight, row); err != nil {
				return nil, err
			}
		}

	}
	for range padding {
		pdf.AddPage()
	}
	if err := addFutureReader(&pdf, bleed, makeOrnament(edition.repository, edition.sha, volume), edition.generated.UTC().Year()); err != nil {
		return nil, err
	}
	return pdf.GetBytesPdfReturnErr()
}
