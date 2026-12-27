package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExistingOutput(t *testing.T) {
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
