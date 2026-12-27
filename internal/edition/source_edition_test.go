package edition

import (
	"reflect"
	"strings"
	"testing"

	sourcepkg "sourcebound/internal/source"
)

func TestSelectSourceEdition(t *testing.T) {
	files := []sourcepkg.SourceFile{
		{Name: "setup.py", Data: []byte(`build_input = "devscripts/build.py"`)},
		{Name: "devscripts/build.py"}, {Name: "devscripts/release.py"},
		{Name: "youtube_dl/extractor/youtube.py"}, {Name: "youtube_dl/data.json"},
		{Name: "test/fixture.json"}, {Name: "test/test_core.py"},
		{Name: ".github/workflows/check.yml"}, {Name: "docs/usage.md"},
		{Name: "docs/design.md"}, {Name: "LICENSE"}, {Name: "ChangeLog"},
	}
	options := EditionOptions{Include: []string{"test/test_core.py"}, Exclude: []string{"docs/usage.md"}}
	if err := options.Validate("owner/project"); err != nil || options.Mode != sourceEdition {
		t.Fatalf("invalid default options: %+v (%v)", options, err)
	}
	selected, omitted, err := SelectEditionFiles(files, options)
	var paths []string
	for _, file := range selected {
		paths = append(paths, file.Name)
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
	full, omitted, err := SelectEditionFiles(files, EditionOptions{Mode: FullEdition})
	if err != nil || len(full) != len(files) || len(omitted) != 0 {
		t.Fatalf("full edition discarded files: %v (%v)", omitted, err)
	}
}
