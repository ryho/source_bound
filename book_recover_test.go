package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestDenseBookScanRoundTrip(t *testing.T) {
	tool, err := exec.LookPath("pdftoppm")
	if err != nil {
		t.Skip("install Poppler to test scan recovery")
	}
	data := bytes.Repeat([]byte(alphabet+"  \t\\café\r\n"), 62)
	data = append(data, []byte("last line  ")...)
	edition := repositoryEdition{repository: "owner/repo", branch: "main",
		sha: "0123456789abcdef0123456789abcdef01234567", committed: time.Now()}
	book, err := renderFiles([]sourceFile{{name: "sample.txt", data: data}}, &edition)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pdf := filepath.Join(dir, "book.pdf")
	if err := os.WriteFile(pdf, book, 0600); err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(dir, "page")
	if output, err := exec.Command(tool, "-f", "4", "-gray", "-r", "300", "-png", pdf, prefix).CombinedOutput(); err != nil {
		t.Fatalf("rasterize: %v: %s", err, output)
	}
	scans, err := filepath.Glob(prefix + "-*.png")
	if err != nil || len(scans) < 3 {
		t.Fatalf("expected calibration and multiple source pages, got %v (%v)", scans, err)
	}
	output := filepath.Join(dir, "recovered.txt")
	slices.Reverse(scans[1:])
	args := []string{"recover-book", scans[0], fmt.Sprintf("%x", sha256.Sum256(data)), output}
	if err := run(append(args, scans[1:]...)); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(output)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("could not recover original bytes: %v", err)
	}
}
