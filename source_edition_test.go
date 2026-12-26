package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestSelectSourceEdition(t *testing.T) {
	files := []sourceFile{
		{name: "setup.py", data: []byte(`build_input = "devscripts/build.py"`)},
		{name: "devscripts/build.py"}, {name: "devscripts/release.py"},
		{name: "youtube_dl/extractor/youtube.py"}, {name: "youtube_dl/data.json"},
		{name: "test/fixture.json"}, {name: "test/test_core.py"},
		{name: ".github/workflows/check.yml"}, {name: "docs/usage.md"},
		{name: "docs/design.md"}, {name: "LICENSE"}, {name: "ChangeLog"},
	}
	options := editionOptions{Include: []string{"test/test_core.py"}, Exclude: []string{"docs/usage.md"}}
	if err := options.validate("owner/project"); err != nil || options.Mode != sourceEdition {
		t.Fatalf("invalid default options: %+v (%v)", options, err)
	}
	selected, omitted, err := selectEditionFiles(files, options)
	var paths []string
	for _, file := range selected {
		paths = append(paths, file.name)
	}
	want := []string{"setup.py", "devscripts/build.py", "youtube_dl/extractor/youtube.py",
		"youtube_dl/data.json", "test/test_core.py", "LICENSE"}
	if err != nil || !reflect.DeepEqual(paths, want) {
		t.Fatalf("selected %v; want %v (%v)", paths, want, err)
	}
	if len(omitted) != 6 || !strings.Contains(strings.Join(omitted, "\n"), "docs/usage.md — Excluded by request") ||
		!strings.Contains(strings.Join(omitted, "\n"), "ChangeLog — Release history") {
		t.Fatalf("unexpected omissions: %v", omitted)
	}
	full, omitted, err := selectEditionFiles(files, editionOptions{Mode: fullEdition})
	if err != nil || len(full) != len(files) || len(omitted) != 0 {
		t.Fatalf("full edition discarded files: %v (%v)", omitted, err)
	}
}
