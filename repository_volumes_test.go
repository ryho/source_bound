package main

import (
	"bytes"
	"crypto/sha256"
	"strings"
	"testing"
)

func TestRepositoryVolumesPreserveSplitFile(t *testing.T) {
	// One more source page than fits alongside the volume's front matter.
	count := maxPaperbackPages - bookFrontPages(1) + 1
	data := []byte(strings.Repeat("source\n", count*bookRows))
	pages, contents, err := paginateFiles([]sourceFile{{name: "large.txt", data: data}}, true)
	if err != nil {
		t.Fatal(err)
	}
	volumes := planRepositoryVolumes(pages, contents, 0)
	if len(volumes) != 2 {
		t.Fatalf("got %d volumes, want 2", len(volumes))
	}
	var recovered []byte
	for _, volume := range volumes {
		if len(volume.pages)+bookFrontPages(len(volume.contents)) > maxPaperbackPages {
			t.Fatal("volume exceeds the page limit")
		}
		entry := volume.contents[0]
		if entry.start != 0 || entry.pages != len(volume.pages) || entry.sha != sha256.Sum256(data) {
			t.Fatalf("invalid contents entry for split file: %+v", entry)
		}
		for _, page := range volume.pages {
			recovered = append(recovered, page.data...)
		}
	}
	first, second := volumes[0].pages, volumes[1].pages
	if first[len(first)-1].part+1 != second[0].part || second[0].parts != count || second[0].fileID != first[0].fileID {
		t.Fatal("file numbering changed at the volume boundary")
	}
	if !bytes.Equal(recovered, data) {
		t.Fatal("volume split changed the file bytes")
	}
}

func TestNoticesAreScopedAndCountTowardVolumeLimit(t *testing.T) {
	selected := []sourceFile{
		{"main.go", []byte("// SPDX-License-Identifier: MIT\n// Copyright 2026 Example Author\npackage main")},
		{"vendor/kept/example.go", []byte("package example")},
	}
	archive := append([]sourceFile{
		{"LICENSE", []byte(testUnlicense)},
		{"NOTICE", []byte("Project attribution")},
		{"vendor/kept/COPYING", []byte("Included dependency attribution")},
		{"vendor/omitted/LICENSE", []byte("Unrelated appendix text")},
	}, selected...)
	appendix, err := repositoryNotices(archive, selected)
	if err != nil {
		t.Fatal(err)
	}
	var body strings.Builder
	for _, page := range appendix {
		for _, row := range page {
			body.WriteString(row + "\n")
		}
	}
	for _, text := range []string{"Project attribution", "Included dependency attribution", "Copyright 2026 Example Author", "SPDX-License-Identifier: MIT"} {
		if !strings.Contains(body.String(), text) {
			t.Fatalf("appendix missing %q", text)
		}
	}
	if strings.Contains(body.String(), "Unrelated appendix text") {
		t.Fatal("included a notice for an unrelated directory")
	}

	// With a full source layout, the appendix must cause a second volume.
	sourcePages := maxPaperbackPages - bookFrontPages(1)
	volumes := planRepositoryVolumes(make([]sourcePage, sourcePages), []bookEntry{{pages: sourcePages}}, len(appendix))
	if len(volumes) != 2 {
		t.Fatalf("got %d volumes, want 2", len(volumes))
	}
	for _, volume := range volumes {
		if len(volume.pages)+bookFrontPages(len(volume.contents))+len(appendix) > maxPaperbackPages {
			t.Fatal("volume with notices exceeds the paperback limit")
		}
	}
}
