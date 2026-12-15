package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/signintech/gopdf"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
)

type sourcePage struct {
	rows                []string
	newlines            uint64 // Bit i marks an original LF after printed row i.
	data                []byte
	title               string
	legacy              bool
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

func render(name string, data []byte) ([]byte, error) {
	return renderFiles([]sourceFile{{name: name, data: data}}, nil)
}

func renderFiles(files []sourceFile, edition *repositoryEdition) ([]byte, error) {
	pages, contents, err := paginateFiles(files, edition != nil)
	if err != nil {
		return nil, err
	}
	return renderPages(pages, contents, edition, 0, 0, 0, 0, nil)
}

func paginateFiles(files []sourceFile, book bool) ([]sourcePage, []bookEntry, error) {
	var pages []sourcePage
	var contents []bookEntry
	pageLimit := maxSourcePages
	rowLimit, widthLimit := maxRows, columns
	if book {
		pageLimit = maxRepositoryPages
		rowLimit, widthLimit = bookRows, bookColumns
		files = readmeFirst(files)
	}
	for _, file := range files {
		filePages, ok := paginate(file.data, pageLimit-len(pages), rowLimit, widthLimit)
		if !ok {
			return nil, nil, fmt.Errorf("source exceeds the %d-page limit after wrapping", pageLimit)
		}
		// Keep emitting SB1 when a file fits its original layout.
		if !book && len(filePages) == 1 {
			page := &filePages[0]
			allRows := (uint64(1) << len(page.rows)) - 1
			switch {
			case page.newlines == allRows>>1:
				page.legacy = true
			case page.newlines == allRows && len(page.rows) < maxRows:
				page.rows = append(page.rows, "")
				page.legacy = true
			}
		}
		for i := range filePages {
			filePages[i].title = file.name
			filePages[i].fileID, filePages[i].part, filePages[i].parts = len(contents)+1, i+1, len(filePages)
		}
		if book {
			contents = append(contents, bookEntry{file.name, len(pages), len(filePages), sha256.Sum256(file.data)})
		}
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
	if err := pdf.SetFont("Listing", "", 10); err != nil {
		return nil, err
	}
	glyphWidth, err := pdf.MeasureTextWidth("0")
	if err != nil {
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
	grid := func(top int, text string) error {
		if text == "" {
			return nil
		}
		if err := pdf.SetFont("Listing", "", 10); err != nil {
			return err
		}
		// Go Mono glyphs share an advance. Set the gap to keep the same
		// fixed grid while writing each row as a single PDF text run.
		if err := pdf.SetCharSpacing(cellWidth - glyphWidth); err != nil {
			return err
		}
		pdf.SetXY(left+(cellWidth-glyphWidth)/2, float64(top+11))
		return pdf.Text(text)
	}
	fitTitle := func(name string) (string, error) {
		if err := pdf.SetFont("Title", "", 18); err != nil {
			return "", err
		}
		if err := pdf.SetCharSpacing(0); err != nil {
			return "", err
		}
		title := []rune(strings.ToValidUTF8(name, "?"))
		if len(title) > 256 {
			title = append(title[:253], '.', '.', '.')
		}
		for {
			width, err := pdf.MeasureTextWidth(string(title))
			if err != nil {
				return "", err
			}
			if width <= pageWidth-2*left || len(title) < 4 {
				return string(title), nil
			}
			title = append(title[:len(title)-4], '.', '.', '.')
		}
	}
	var title string
	var frontPages int
	if edition != nil {
		frontPages, err = addBookFrontMatter(&pdf, label, *edition, bookGrid, contents, pages, volume, volumes, bleed, len(appendix))
		if err != nil {
			return nil, err
		}
		for i, rows := range appendix {
			pdf.AddPage()
			title := "License and notices"
			if i > 0 {
				title += " (continued)"
			}
			if err := label(bookGridLeft, 66, 22, title); err != nil {
				return nil, err
			}
			if err := label(510, 745, 9, fmt.Sprintf("%d / %d", bookFrontPagesForRows(bookContentsRowCount(contents))+i+1, frontPages+len(pages)+padding)); err != nil {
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
	for i, page := range pages {
		if i > 0 || frontPages > 0 {
			pdf.AddPage()
		}
		if frontPages > 0 {
			pdf.SetXY(left+bleed, 36+bleed)
			pdf.SetAnchor(bookAnchor(i))
		}
		if edition != nil {
			comment := commentForFile(page.title)
			pageNumber := fmt.Sprintf("%d / %d", frontPages+i+1, frontPages+len(pages)+padding)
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
			continue
		}
		if i == 0 || page.title != pages[i-1].title {
			title, err = fitTitle(page.title)
			if err != nil {
				return nil, err
			}
		}
		header := fmt.Sprintf("SB2 %d %x", len(page.rows), page.newlines)
		format := "2"
		checksum := "PAGE CHECKSUM   /   SHA-256"
		if page.legacy {
			header = fmt.Sprintf("SB1 %d", len(page.rows))
			format = "1"
			checksum = "FILE CHECKSUM   /   SHA-256"
		}
		for _, l := range []struct {
			y, size int
			text    string
		}{
			{43, 9, "SOURCEBOUND   /   SOURCE EDITION"},
			{76, 18, title},
			{598, 9, "CHARACTER REFERENCE"},
			{669, 9, checksum},
			{745, 9, "Source Bound format " + format + "   /   Full-page scan   /   US Letter"},
		} {
			if err := label(left, float64(l.y), l.size, l.text); err != nil {
				return nil, err
			}
		}
		if err := label(510, 745, 9, fmt.Sprintf("%d / %d", frontPages+i+1, frontPages+len(pages)+len(appendix)+padding)); err != nil {
			return nil, err
		}
		if err := grid(headerTop, header); err != nil {
			return nil, err
		}
		for j, row := range page.rows {
			if err := grid(bodyTop+j*rowHeight, row); err != nil {
				return nil, err
			}
		}
		if err := grid(alphabetTop, alphabet[:columns]); err != nil {
			return nil, err
		}
		if err := grid(alphabetTop+rowHeight, alphabet[columns:]); err != nil {
			return nil, err
		}
		if err := grid(digestTop, fmt.Sprintf("%x", sha256.Sum256(page.data))); err != nil {
			return nil, err
		}
	}
	for range padding {
		pdf.AddPage()
	}
	return pdf.GetBytesPdfReturnErr()
}
