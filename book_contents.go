package main

const bookCalibrationPage = 4
const bookClosingPages = 1
const bookContentsRows = 56
const bookContentsTop = 122
const bookContentsHeader = "SB3 CONTENTS"

func bookPathRows(name string) []string {
	var rows []string
	for remaining := []byte(name); len(remaining) > 0; {
		n := textRowLength(remaining, bookColumns-2)
		rows = append(rows, "P "+encodeLine(remaining[:n]))
		remaining = remaining[n:]
	}
	return rows
}

func bookContentsRowCount(entries []bookEntry) int {
	count := 0
	for _, entry := range entries {
		count += len(bookPathRows(entry.path)) + 1
	}
	return count
}

func bookFrontPagesForRows(rows int) int {
	return bookCalibrationPage + (rows+bookContentsRows-1)/bookContentsRows
}
