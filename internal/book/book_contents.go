package book

const BookCalibrationPage = 4

const BookClosingPages = 1

const bookContentsRows = 56

const bookContentsTop = 122

const bookContentsHeader = "SB3 CONTENTS"

func bookPathRows(name string) []string {
	var rows []string
	for remaining := []byte(name); len(remaining) > 0; {
		n := textRowLength(remaining, BookColumns-2)
		rows = append(rows, "P "+EncodeLine(remaining[:n]))
		remaining = remaining[n:]
	}
	return rows
}

func bookContentsRowCount(entries []BookEntry) int {
	count := 0
	for _, entry := range entries {
		count += len(bookPathRows(entry.Path)) + 1
	}
	return count
}

func bookFrontPagesForRows(rows int) int {
	return BookCalibrationPage + (rows+bookContentsRows-1)/bookContentsRows
}
