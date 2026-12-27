package app

import (
	"errors"
	"image"
	"mime/multipart"
	"net/http"

	bookpkg "sourcebound/internal/book"
)

const maxBookScanUpload = 4 << 20

const maxBookScans = 10

func recoverBookHTTP(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBookScanUpload+(32<<10))
	if err := r.ParseMultipartForm(maxBookScanUpload + (32 << 10)); err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			writeAPIError(w, http.StatusRequestEntityTooLarge, "Scans exceed the 4 MiB total upload limit.")
			return
		}
		writeAPIError(w, http.StatusBadRequest, "Could not read the scan upload.")
		return
	}
	defer r.MultipartForm.RemoveAll()
	scans := r.MultipartForm.File["scans"]
	if len(scans) < 3 || len(scans) > maxBookScans {
		writeAPIError(w, http.StatusBadRequest, "Upload between three and ten scans, starting with calibration and table of contents.")
		return
	}

	var size int64
	for _, files := range r.MultipartForm.File {
		for _, file := range files {
			size += file.Size
		}
	}
	if size > maxBookScanUpload {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "Scans exceed the 4 MiB total upload limit.")
		return
	}
	calibration, err := decodeBookUpload(scans[0])
	if err != nil {
		writeAPIError(w, http.StatusUnprocessableEntity, "Calibration scan: "+err.Error())
		return
	}
	archive, err := bookpkg.RecoverBookZIP(calibration, len(scans)-1, func(i int) (image.Image, error) {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		return decodeBookUpload(scans[i+1])
	})
	if err != nil {
		writeAPIError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeFileResponse(w, "application/zip", "recovered.zip", archive)
}

func decodeBookUpload(header *multipart.FileHeader) (image.Image, error) {
	file, err := header.Open()
	if err != nil {
		return nil, errors.New("could not open the scan image")
	}
	defer file.Close()
	config, _, err := image.DecodeConfig(file)
	if err != nil {
		return nil, errors.New("could not read the scan image")
	}
	if config.Width < 1 || config.Height < 1 ||
		config.Width > maxScanDimension || config.Height > maxScanDimension ||
		config.Width*config.Height > maxScanPixels {
		return nil, errors.New("scan dimensions exceed the limit")
	}
	if _, err := file.Seek(0, 0); err != nil {
		return nil, errors.New("could not read the scan image")
	}
	scan, _, err := image.Decode(file)
	if err != nil {
		return nil, errors.New("could not decode the scan image")
	}
	return scan, nil
}
