package main

import (
	"archive/zip"
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	secondName := "nested/" + strings.Repeat("x", 105) + ".html"
	secondData := []byte("<p>another file</p>\n")
	book, err := renderFiles([]sourceFile{{name: "sample.txt", data: data}, {name: secondName, data: secondData}}, &edition)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pdf := filepath.Join(dir, "book.pdf")
	if err := os.WriteFile(pdf, book, 0600); err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(dir, "page")
	if output, err := exec.Command(tool, "-f", "3", "-gray", "-r", "300", "-png", pdf, prefix).CombinedOutput(); err != nil {
		t.Fatalf("rasterize: %v: %s", err, output)
	}
	scans, err := filepath.Glob(prefix + "-*.png")
	if err != nil || len(scans) < 5 {
		t.Fatalf("expected calibration and multiple source pages, got %v (%v)", scans, err)
	}
	var upload bytes.Buffer
	form := multipart.NewWriter(&upload)
	for _, path := range scans {
		part, err := form.CreateFormFile("scans", filepath.Base(path))
		if err != nil {
			t.Fatal(err)
		}
		scan, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(scan); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/recover-book", &upload)
	request.Header.Set("Content-Type", form.FormDataContentType())
	response := httptest.NewRecorder()
	apiHandler(nil).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("book scan upload failed: %d %s", response.Code, response.Body)
	}
	archive, err := zip.NewReader(bytes.NewReader(response.Body.Bytes()), int64(response.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]byte{"sample.txt": data, secondName: secondData}
	if len(archive.File) != len(want) {
		t.Fatalf("unexpected archive entry count: %d", len(archive.File))
	}
	for _, file := range archive.File {
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(reader)
		reader.Close()
		if err != nil || !bytes.Equal(got, want[file.Name]) {
			t.Fatalf("incorrect archive entry %q: %v", file.Name, err)
		}
		delete(want, file.Name)
	}

}
