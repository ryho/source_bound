package book_test

import (
	"bytes"
	"testing"

	bookpkg "sourcebound/internal/book"
)

func TestLineEncoding(t *testing.T) {
	var all []byte
	for i := 0; i < 256; i++ {
		all = append(all, byte(i))
	}
	all = append(all, ' ', ' ')
	got, err := bookpkg.DecodeLine(bookpkg.EncodeLine(all))
	if err != nil || !bytes.Equal(got, all) {
		t.Fatalf("byte encoding failed: %v", err)
	}
	for _, bad := range []string{`\`, `\xF`, `\xgg`, `\z`} {
		if _, err := bookpkg.DecodeLine(bad); err == nil {
			t.Errorf("accepted invalid escape %q", bad)
		}
	}
}

func TestPageLimits(t *testing.T) {
	if _, ok := bookpkg.Paginate(bytes.Repeat([]byte{'\n'}, bookpkg.BookRows+1), 1, bookpkg.BookRows, bookpkg.BookColumns); ok {
		t.Fatal("accepted more than the maximum number of pages")
	}
}
