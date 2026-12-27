package source

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"testing"
)

func TestGitHubArchiveDownloadLimit(t *testing.T) {
	var body bytes.Buffer
	// Keep the midpoint of the compressed stream inside the file data.
	gz, err := gzip.NewWriterLevel(&body, gzip.NoCompression)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(gz)
	data := bytes.Repeat([]byte("hello\n"), 2048)
	if err := tw.WriteHeader(&tar.Header{Name: "repo/README", Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	size := int64(body.Len())
	read := func(limit int64) ([]SourceFile, int, error) {
		return readLimitedRepositoryArchive(&io.LimitedReader{R: bytes.NewReader(body.Bytes()), N: limit + 1})
	}
	for _, limit := range []int64{size / 2, size - 1} {
		if _, _, err := read(limit); !errors.Is(err, errGitHubArchiveTooLarge) {
			t.Fatalf("limit %d: got %v, want download limit error", limit, err)
		}
	}
	if files, _, err := read(size); err != nil || len(files) != 1 || !bytes.Equal(files[0].Data, data) {
		t.Fatalf("archive at exact limit: got %d files, error %v", len(files), err)
	}
	if _, _, err := readRepositoryArchive(bytes.NewReader(body.Bytes()[:size/2])); err == nil || errors.Is(err, errGitHubArchiveTooLarge) {
		t.Fatalf("truncated archive: expected a read error, got %v", err)
	}
}
