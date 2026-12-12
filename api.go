package main

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"image"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	apiv1 "sourcebound/api/v1"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const (
	maxMetadataBytes = 4 << 10
	maxScanBytes     = 32 << 20
	maxScanPixels    = 20_000_000
	maxScanDimension = 10_000
)

//go:embed web/index.html
var indexHTML []byte

func serve(address string) error {
	filename := os.Getenv("SOURCEBOUND_DB")
	if filename == "" {
		filename = "sourcebound.db"
	}
	jobs, err := openRepositoryJobs(filename)
	if err != nil {
		return err
	}
	defer jobs.db.Close()
	jobs.checkout, err = loadCheckout()
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		jobs.run(ctx, githubArchiveClient())
	}()

	server := &http.Server{
		Addr:              address,
		Handler:           apiHandler(jobs),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
		}
	}()
	err = server.Serve(listener)
	stop()
	<-shutdownDone
	<-workerDone
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func apiHandler(jobs *repositoryJobs) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})
	mux.HandleFunc("POST /v1/render", renderHTTP)
	mux.HandleFunc("POST /v1/recover", recoverHTTP)
	if jobs != nil {
		jobs.routes(mux)
	}
	return mux
}

func renderHTTP(w http.ResponseWriter, r *http.Request) {
	var metadata apiv1.RenderMetadata
	limitMessage := fmt.Sprintf("This source file exceeds %d KiB. Choose a smaller file.", maxSourceBytes>>10)
	source, filename, ok := readUpload(w, r, maxSourceBytes, limitMessage, &metadata)
	if !ok {
		return
	}
	title := metadata.GetTitle()
	if title == "" {
		title = filename
	}
	pdf, err := render(title, source)
	if err != nil {
		writeAPIError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeFileResponse(w, "application/pdf", "source.pdf", pdf)
}

func recoverHTTP(w http.ResponseWriter, r *http.Request) {
	limitMessage := fmt.Sprintf("This scan exceeds %d MiB. Try an upright, full-page grayscale scan at 300 DPI saved as PNG or JPEG.", maxScanBytes>>20)
	data, _, ok := readUpload(w, r, maxScanBytes, limitMessage, nil)
	if !ok {
		return
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		writeAPIError(w, http.StatusUnprocessableEntity, "could not read the scan image")
		return
	}
	if config.Width < 1 || config.Height < 1 ||
		config.Width > maxScanDimension || config.Height > maxScanDimension ||
		config.Width*config.Height > maxScanPixels {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "scan dimensions exceed the limit")
		return
	}
	scan, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		writeAPIError(w, http.StatusUnprocessableEntity, "could not decode the scan image")
		return
	}
	source, err := recoverPage(scan)
	if err != nil {
		writeAPIError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeFileResponse(w, "application/octet-stream", "recovered", source)
}

// A non-nil metadata message allows an optional metadata part.
func readUpload(w http.ResponseWriter, r *http.Request, fileLimit int, fileLimitMessage string, metadata *apiv1.RenderMetadata) ([]byte, string, bool) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "multipart/form-data" {
		writeAPIError(w, http.StatusUnsupportedMediaType, "expected multipart/form-data")
		return nil, "", false
	}
	// In addition to the payloads, allow space for part headers and boundaries.
	r.Body = http.MaxBytesReader(w, r.Body, int64(fileLimit+maxMetadataBytes+(32<<10)))
	reader, err := r.MultipartReader()
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid multipart boundary")
		return nil, "", false
	}
	var file []byte
	var filename string
	seenMetadata := false
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeUploadError(w, err)
			return nil, "", false
		}
		name := part.FormName()
		limit := fileLimit
		switch {
		case name == "file" && filename == "" && part.FileName() != "":
			filename = part.FileName()
		case name == "metadata" && metadata != nil && !seenMetadata:
			seenMetadata = true
			limit = maxMetadataBytes
		default:
			writeAPIError(w, http.StatusBadRequest, "unexpected or duplicate multipart part")
			return nil, "", false
		}
		data, err := io.ReadAll(io.LimitReader(part, int64(limit)+1))
		if err != nil {
			writeUploadError(w, err)
			return nil, "", false
		}
		if len(data) > limit {
			message := fileLimitMessage
			if name == "metadata" {
				message = fmt.Sprintf("Render metadata exceeds %d KiB. Try a shorter page title.", maxMetadataBytes>>10)
			}
			writeAPIError(w, http.StatusRequestEntityTooLarge, message)
			return nil, "", false
		}
		if name == "file" {
			file = data
			continue
		}

		contentType := part.Header.Get("Content-Type")
		switch mediaType, _, _ := mime.ParseMediaType(contentType); {
		case contentType == "", mediaType == "application/json", mediaType == "text/plain":
			err = protojson.Unmarshal(data, metadata)
		case mediaType == "application/proto", mediaType == "application/protobuf":
			err = proto.Unmarshal(data, metadata)
		default:
			writeAPIError(w, http.StatusUnsupportedMediaType, "expected JSON or Protobuf metadata")
			return nil, "", false
		}
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "invalid render metadata")
			return nil, "", false
		}
	}
	if filename == "" {
		writeAPIError(w, http.StatusBadRequest, "missing file part")
		return nil, "", false
	}
	return file, filename, true
}

func writeUploadError(w http.ResponseWriter, err error) {
	var limitErr *http.MaxBytesError
	if errors.As(err, &limitErr) || errors.Is(err, multipart.ErrMessageTooLarge) {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "multipart upload exceeds the limit")
		return
	}
	writeAPIError(w, http.StatusBadRequest, "could not read multipart upload")
}

func writeAPIError(w http.ResponseWriter, status int, message string) {
	writeProtoJSON(w, status, &apiv1.Error{Message: message})
}

func writeProtoJSON(w http.ResponseWriter, status int, message proto.Message) {
	data, err := protojson.Marshal(message)
	if err != nil {
		data = []byte(`{"message":"request failed"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func writeFileResponse(w http.ResponseWriter, mediaType, filename string, data []byte) {
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	_, _ = w.Write(data)
}
