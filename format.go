package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"strings"
)

// SB1 coordinates are US Letter PDF points measured from the top left.
const (
	pageWidth      = 612
	pageHeight     = 792
	left           = 50
	cellWidth      = 8
	rowHeight      = 16
	columns        = 64
	maxRows        = 26
	maxSourcePages = 512
	maxSourceBytes = maxSourcePages * maxRows * (columns + 1)
	headerTop      = 102
	bodyTop        = 136
	alphabetTop    = 608
	digestTop      = 678
	alphabet       = " !\"#$%&'()*+,-./0123456789:;<=>?@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\\]^_`abcdefghijklmnopqrstuvwxyz{|}~"
)

// textRowLength finds the longest prefix that fits, including the extra
// cell needed for each space that would land at the end of the row.
func textRowLength(line []byte, widthLimit int) int {
	width, spaces, end := 0, 0, 0
	for i, c := range line {
		switch {
		case c == ' ':
			width++
			spaces++
		case c == '\t' || c == '\r' || c == '\\':
			width += 2
			spaces = 0
		case c > ' ' && c <= '~':
			width++
			spaces = 0
		default:
			width += 4
			spaces = 0
		}
		if width > widthLimit {
			break
		}
		if width+spaces <= widthLimit {
			end = i + 1
		}
	}
	return end
}

func encodeLine(line []byte) string {
	visible := bytes.TrimRight(line, " ")
	var out strings.Builder
	for _, c := range visible {
		switch c {
		case '\t':
			out.WriteString(`\t`)
		case '\r':
			out.WriteString(`\r`)
		case '\\':
			out.WriteString(`\\`)
		default:
			if c >= ' ' && c <= '~' {
				out.WriteByte(c)
			} else {
				fmt.Fprintf(&out, `\x%02x`, c)
			}
		}
	}
	out.WriteString(strings.Repeat(`\s`, len(line)-len(visible)))
	return out.String()
}

func decodeLine(line string) ([]byte, error) {
	out := make([]byte, 0, len(line))
	for i := 0; i < len(line); i++ {
		if line[i] != '\\' {
			out = append(out, line[i])
			continue
		}
		i++
		if i == len(line) {
			return nil, fmt.Errorf("incomplete escape")
		}
		switch line[i] {
		case 't':
			out = append(out, '\t')
		case 'r':
			out = append(out, '\r')
		case 's':
			out = append(out, ' ')
		case '\\':
			out = append(out, '\\')
		case 'x':
			if i+2 >= len(line) {
				return nil, fmt.Errorf("incomplete hex escape")
			}
			v, err := hex.DecodeString(line[i+1 : i+3])
			if err != nil {
				return nil, fmt.Errorf("invalid hex escape: %w", err)
			}
			out = append(out, v[0])
			i += 2
		default:
			return nil, fmt.Errorf("unknown escape %q", line[i])
		}
	}
	return out, nil
}
