package cover

import (
	"strings"
	"unicode"

	"github.com/signintech/gopdf"
)

// Keep both the directory and filename visible for paths that exceed a row.
func FitBookLine(pdf *gopdf.GoPdf, value string, width float64) (string, error) {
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
