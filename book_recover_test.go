package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/draw"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
)

func TestScanBounds(t *testing.T) {
	bed := image.Rect(10, 20, 500, 650)
	sheet := image.Rect(32, 60, 457, 610)
	for _, tc := range []struct {
		name        string
		paper, want image.Rectangle
	}{
		{"off center", sheet, sheet},
		{"full frame", bed, bed},
		{"partial border", sheet.Add(image.Pt(-22, 0)), bed},
		{"wrong proportions", image.Rect(32, 60, 457, 575), bed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scan := image.NewGray(bed)
			draw.Draw(scan, tc.paper, image.White, image.Point{}, draw.Src)
			// Isolated bright marks on the bed should not change the detected edge.
			draw.Draw(scan, image.Rect(12, 330, 17, 340), image.White, image.Point{}, draw.Src)
			if got := scanBounds(scan); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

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
	if output, err := exec.Command(tool, "-f", strconv.Itoa(bookCalibrationPage), "-gray", "-r", "300", "-png", pdf, prefix).CombinedOutput(); err != nil {
		t.Fatalf("rasterize: %v: %s", err, output)
	}
	scans, err := filepath.Glob(prefix + "-*.png")
	if err != nil || len(scans) < 5+bookClosingPages {
		t.Fatalf("expected calibration and multiple source pages, got %v (%v)", scans, err)
	}
	// The closing letter is not part of the recovery data.
	upload, contentType := scanUpload(t, scans[:len(scans)-bookClosingPages])
	request := httptest.NewRequest(http.MethodPost, "/v1/recover-book", upload)
	request.Header.Set("Content-Type", contentType)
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

func scanUpload(t *testing.T, scans []string) (*bytes.Buffer, string) {
	t.Helper()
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
	return &upload, form.FormDataContentType()
}

func TestHomepageRecovery(t *testing.T) {
	upload, contentType := scanUpload(t, []string{
		"site/sample/04-calibration.jpg", "site/sample/05-contents.jpg", "site/sample/06-source.jpg",
	})
	const path = "/v1/recover-book"
	event := events.APIGatewayV2HTTPRequest{
		Version: "2.0", RawPath: path,
		Headers:         map[string]string{"content-type": contentType},
		IsBase64Encoded: true, Body: base64.StdEncoding.EncodeToString(upload.Bytes()),
		RequestContext: events.APIGatewayV2HTTPRequestContext{
			DomainName: "example.test",
			HTTP:       events.APIGatewayV2HTTPRequestContextHTTPDescription{Method: "POST", Path: path},
		},
	}
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	out, err := newLambdaHandler(nil, apiHandler(nil))(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	response := out.(events.APIGatewayV2HTTPResponse)
	if response.StatusCode != http.StatusOK || !response.IsBase64Encoded {
		t.Fatalf("unexpected recovery response: %d %s", response.StatusCode, response.Body)
	}
	data, err := base64.StdEncoding.DecodeString(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	const name = "examples/greeting.go"
	want, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	got, err := fs.ReadFile(archive, name)
	if err != nil || len(archive.File) != 1 || !bytes.Equal(got, want) {
		t.Fatalf("unexpected homepage archive: %v", err)
	}
}
