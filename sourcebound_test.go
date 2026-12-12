package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

func raster(t *testing.T, pdf, dir string) string {
	t.Helper()
	tool, err := exec.LookPath("pdftoppm")
	if err != nil {
		t.Skip("install Poppler to run the scan integration tests")
	}
	prefix := filepath.Join(dir, "page")
	cmd := exec.Command(tool, "-singlefile", "-r", "300", "-png", pdf, prefix)
	if message, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("rasterize: %v: %s", err, message)
	}
	return prefix + ".png"
}

func verifyRecovery(t *testing.T, scan, dir string, want []byte) {
	t.Helper()
	out := filepath.Join(dir, "recovered")
	if err := run([]string{"recover", scan, out}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("recovered bytes differ: %v", err)
	}
}

func TestLegacyProof(t *testing.T) {
	dir := t.TempDir()
	want, err := os.ReadFile("testdata/greeting.py")
	if err != nil {
		t.Fatal(err)
	}
	verifyRecovery(t, raster(t, "testdata/sb1-python.pdf", dir), dir, want)
}

func TestRoundTripAndDamage(t *testing.T) {
	dir := t.TempDir()
	src, pdf := filepath.Join(dir, "build.txt"), filepath.Join(dir, "book.pdf")
	data := []byte("build:\r\n\t@echo \"0Ol1I\"  \r\n\n  braces = {1: \"[\\\\]\"}  \ncafé")
	// Exercise lookalikes across different grid positions, including I/l and O/Q.
	for i := 0; i < 18; i++ {
		start := (i * 7) % len(alphabet)
		data = append(data, '\n')
		data = append(data, (alphabet + alphabet)[start:start+54]...)
	}
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"render", src, pdf}); err != nil {
		t.Fatal(err)
	}
	scan := raster(t, pdf, dir)
	verifyRecovery(t, scan, dir, data)

	f, err := os.Open(scan)
	if err != nil {
		t.Fatal(err)
	}
	page, err := png.Decode(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	damaged := image.NewGray(page.Bounds())
	draw.Draw(damaged, damaged.Bounds(), page, image.Point{}, draw.Src)
	box := image.Rect(left*300/72, bodyTop*300/72,
		(left+cellWidth)*300/72, (bodyTop+rowHeight)*300/72)
	draw.Draw(damaged, box, image.NewUniform(color.White), image.Point{}, draw.Src)
	if _, err := recoverPage(damaged); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch after erasing first glyph; got %v", err)
	}
}

func TestPageLimitsAndExistingOutput(t *testing.T) {
	for _, data := range []string{strings.Repeat("x", columns+1), strings.Repeat("\n", maxRows)} {
		if _, err := render("example", []byte(data)); err == nil {
			t.Fatal("oversize input accepted")
		}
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
