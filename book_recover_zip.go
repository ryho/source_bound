package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"io/fs"
	"sort"
	"strconv"
	"strings"
)

type scannedBookEntry struct {
	name string
	hash string
}

type scannedBookFile struct {
	count int
	parts map[int][]byte
}

func recoverBookZIP(calibration image.Image, scanCount int, scanAt func(int) (image.Image, error)) ([]byte, error) {
	reference, err := bookCalibration(calibration)
	if err != nil {
		return nil, err
	}
	entries := make(map[int]scannedBookEntry)
	files := make(map[int]*scannedBookFile)
	var name string
	for i := range scanCount {
		scan, err := scanAt(i)
		if err != nil {
			return nil, fmt.Errorf("scan %d: %w", i+2, err)
		}
		page, err := normalizeScan(scan)
		if err != nil {
			return nil, fmt.Errorf("scan %d: %w", i+2, err)
		}
		readRow, err := scanRowReader(reference, bookSampler(page), bookColumns, bookBodyTop, bookRowHeight, bookColumns)
		if err != nil {
			return nil, err
		}
		switch readRow(bookHeaderTop) {
		case "SB3 CALIBRATION":
			continue // Additional volumes can include their calibration pages.
		case bookContentsHeader:
			if len(files) > 0 {
				return nil, errors.New("place all table of contents scans before the source scans")
			}
			for row := range bookContentsRows {
				line := readRow(bookContentsTop + row*bookRowHeight)
				if line == "" {
					break
				}
				if fragment, ok := strings.CutPrefix(line, "P "); ok {
					decoded, err := decodeLine(fragment)
					if err != nil {
						return nil, fmt.Errorf("read contents filename: %w", err)
					}
					name += string(decoded)
					continue
				}
				fields := strings.Fields(line)
				if len(fields) != 4 || fields[0] != "H" {
					return nil, fmt.Errorf("unreadable contents entry on scan %d", i+2)
				}
				id, idErr := strconv.Atoi(fields[1])
				digest, digestErr := hex.DecodeString(fields[2])
				if idErr != nil || id < 1 || digestErr != nil || len(digest) != sha256.Size ||
					!fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:\x00") {
					return nil, fmt.Errorf("invalid file entry on contents scan %d", i+2)
				}
				entry := scannedBookEntry{name, strings.ToLower(fields[2])}
				if existing, ok := entries[id]; ok && existing != entry {
					return nil, fmt.Errorf("conflicting contents entries for file %d", id)
				}
				entries[id] = entry
				name = ""
			}
		default:
			if len(entries) == 0 || name != "" {
				return nil, errors.New("scan the complete table of contents before the source pages")
			}
			id, part, count, data, err := decodeBookPage(readRow)
			if err != nil {
				return nil, fmt.Errorf("scan %d: %w", i+2, err)
			}
			if _, ok := entries[id]; !ok {
				return nil, fmt.Errorf("file %d is missing from the scanned contents", id)
			}
			file := files[id]
			if file == nil {
				file = &scannedBookFile{count, make(map[int][]byte)}
				files[id] = file
			}
			if previous, exists := file.parts[part]; count != file.count || exists && !bytes.Equal(previous, data) {
				return nil, fmt.Errorf("conflicting source pages for file %d", id)
			}
			file.parts[part] = data
		}
	}
	if len(files) == 0 {
		return nil, errors.New("upload source pages after the calibration and contents scans")
	}
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	ids := make([]int, 0, len(files))
	for id := range files {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	names := make(map[string]bool, len(files))
	for _, id := range ids {
		entry, file := entries[id], files[id]
		if len(file.parts) != file.count {
			return nil, fmt.Errorf("%s: missing source pages", entry.name)
		}
		var data []byte
		for part := 1; part <= file.count; part++ {
			data = append(data, file.parts[part]...)
		}
		if fmt.Sprintf("%x", sha256.Sum256(data)) != entry.hash {
			return nil, fmt.Errorf("%s: checksum mismatch", entry.name)
		}
		if names[entry.name] {
			return nil, fmt.Errorf("duplicate file path %q", entry.name)
		}
		names[entry.name] = true
		member, err := archive.Create(entry.name)
		if err != nil {
			return nil, err
		}
		if _, err := member.Write(data); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}
