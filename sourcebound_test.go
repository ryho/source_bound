package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestLineEncoding(t *testing.T) {
	var all []byte
	for i := 0; i < 256; i++ {
		all = append(all, byte(i))
	}
	all = append(all, ' ', ' ')
	got, err := decodeLine(encodeLine(all))
	if err != nil || !bytes.Equal(got, all) {
		t.Fatalf("byte encoding failed: %v", err)
	}
	for _, bad := range []string{`\`, `\xF`, `\xgg`, `\z`} {
		if _, err := decodeLine(bad); err == nil {
			t.Errorf("accepted invalid escape %q", bad)
		}
	}
}

func TestPageLimitsAndExistingOutput(t *testing.T) {
	if _, ok := paginate(bytes.Repeat([]byte{'\n'}, bookRows+1), 1, bookRows, bookColumns); ok {
		t.Fatal("accepted more than the maximum number of pages")
	}
	path := filepath.Join(t.TempDir(), "existing")
	if err := saveNew(path, []byte("original")); err != nil {
		t.Fatal(err)
	}
	if err := saveNew(path, []byte("replacement")); !os.IsExist(err) {
		t.Fatalf("expected existing-file error; got %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "original" {
		t.Fatal("existing file changed")
	}
}
