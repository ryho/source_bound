package source

import (
	"archive/zip"
	"bytes"
	"testing"
)

func TestZipSourceNestedArchive(t *testing.T) {
	pack := func(name string, contents []byte) []byte {
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write(contents); err != nil {
			t.Fatal(err)
		}
		if err = w.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	data := pack("inner.zip", pack("src/main.c", []byte("int main(void) {}")))
	files, _, err := readZipSource(data)
	if err != nil || len(files) != 1 || files[0].Name != "inner/src/main.c" {
		t.Fatalf("nested ZIP import: %+v, %v", files, err)
	}
	if _, _, err := readZipSource(pack("../outside.txt", []byte("test"))); err == nil {
		t.Fatal("unsafe ZIP path was accepted")
	}
}
