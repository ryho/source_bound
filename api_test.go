package main

import (
	"bytes"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	apiv1 "sourcebound/api/v1"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func upload(t *testing.T, path string, file []byte, metadataType string, metadata []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if file != nil {
		part, err := writer.CreateFormFile("file", "upload")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(file); err != nil {
			t.Fatal(err)
		}
	}
	if metadataType != "" {
		part, err := writer.CreatePart(textproto.MIMEHeader{
			"Content-Disposition": {`form-data; name="metadata"`},
			"Content-Type":        {metadataType},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(metadata); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, path, &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	response := httptest.NewRecorder()
	apiHandler(nil).ServeHTTP(response, request)
	return response
}

func TestHTTPRoundTrip(t *testing.T) {
	source := []byte("café\r\n\t\\\x00  \r\n")
	wire, err := proto.Marshal(&apiv1.RenderMetadata{Title: "Upload"})
	if err != nil {
		t.Fatal(err)
	}
	for _, metadata := range []struct {
		mediaType string
		data      []byte
	}{
		{"application/json", []byte(`{"title":"Upload"}`)},
		{"application/proto", wire},
	} {
		t.Run(metadata.mediaType, func(t *testing.T) {
			response := upload(t, "/v1/render", source, metadata.mediaType, metadata.data)
			if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/pdf" ||
				!bytes.HasPrefix(response.Body.Bytes(), []byte("%PDF-")) {
				t.Fatalf("expected PDF, got %d with %s", response.Code, response.Header().Get("Content-Type"))
			}
			dir := t.TempDir()
			pdf := filepath.Join(dir, "source.pdf")
			if err := os.WriteFile(pdf, response.Body.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			scan, err := os.ReadFile(raster(t, pdf, dir))
			if err != nil {
				t.Fatal(err)
			}
			response = upload(t, "/v1/recover", scan, "", nil)
			if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/octet-stream" {
				t.Fatalf("expected recovered bytes, got %d: %s", response.Code, response.Body)
			}
			if !bytes.Equal(source, response.Body.Bytes()) {
				t.Fatalf("recovered %q, want %q", response.Body.Bytes(), source)
			}
		})
	}
}

func TestHTTPMultiPageRoundTrip(t *testing.T) {
	tool, err := exec.LookPath("pdftoppm")
	if err != nil {
		t.Skip("install Poppler to run the scan integration tests")
	}
	// One logical line crosses page boundaries and includes multi-cell escapes.
	source := bytes.Repeat([]byte("ab\t\\\x00  \xff"), 240)
	source = append(source, []byte("   \r\n\nnext line\n")...)

	response := upload(t, "/v1/render", source, "", nil)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/pdf" {
		t.Fatalf("expected a multi-page PDF, got %d: %s", response.Code, response.Body)
	}
	dir := t.TempDir()
	pdf := filepath.Join(dir, "source.pdf")
	if err := os.WriteFile(pdf, response.Body.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(tool, "-r", "300", "-png", pdf, filepath.Join(dir, "page"))
	if message, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("rasterize: %v: %s", err, message)
	}
	scans, err := filepath.Glob(filepath.Join(dir, "page-*.png"))
	if err != nil || len(scans) < 2 {
		t.Fatalf("expected multiple page scans, got %v: %v", scans, err)
	}
	var recovered []byte
	for _, scan := range scans {
		image, err := os.ReadFile(scan)
		if err != nil {
			t.Fatal(err)
		}
		response := upload(t, "/v1/recover", image, "", nil)
		if response.Code != http.StatusOK {
			t.Fatalf("recover %s: %d: %s", scan, response.Code, response.Body)
		}
		recovered = append(recovered, response.Body.Bytes()...)
	}
	if !bytes.Equal(recovered, source) {
		t.Fatal("joining the recovered pages did not reproduce the original file")
	}
}

func TestHTTPUploadErrors(t *testing.T) {
	var oversizedScan bytes.Buffer
	if err := png.Encode(&oversizedScan, image.NewGray(image.Rect(0, 0, maxScanDimension+1, 1))); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, path   string
		file         []byte
		metadataType string
		metadata     []byte
		status       int
		message      string
	}{
		{"missing file", "/v1/render", nil, "", nil, http.StatusBadRequest, "missing file part"},
		{"large source", "/v1/render", make([]byte, maxSourceBytes+1), "", nil, http.StatusRequestEntityTooLarge, "source file exceeds"},
		{"large metadata", "/v1/render", []byte{}, "application/json", make([]byte, maxMetadataBytes+1), http.StatusRequestEntityTooLarge, "Try a shorter page title"},
		{"invalid JSON", "/v1/render", []byte{}, "application/json", []byte("{"), http.StatusBadRequest, "invalid render metadata"},
		{"invalid Protobuf", "/v1/render", []byte{}, "application/proto", []byte{0xff}, http.StatusBadRequest, "invalid render metadata"},
		{"wrong media type", "/v1/render", []byte{}, "text/html", nil, http.StatusUnsupportedMediaType, "expected JSON or Protobuf metadata"},
		{"large image dimensions", "/v1/recover", oversizedScan.Bytes(), "", nil, http.StatusRequestEntityTooLarge, "scan dimensions exceed the limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := upload(t, tc.path, tc.file, tc.metadataType, tc.metadata)
			if response.Code != tc.status || response.Header().Get("Content-Type") != "application/json" {
				t.Fatalf("expected %d JSON error, got %d: %s", tc.status, response.Code, response.Body)
			}
			var message apiv1.Error
			if err := protojson.Unmarshal(response.Body.Bytes(), &message); err != nil || !strings.Contains(message.GetMessage(), tc.message) {
				t.Fatalf("invalid error message %q: %v", response.Body, err)
			}
		})
	}
}
