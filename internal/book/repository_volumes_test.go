package book

import (
	"bytes"
	"crypto/sha256"
	"strings"
	"testing"

	sourcepkg "sourcebound/internal/source"
	testutilpkg "sourcebound/internal/testutil"
)

func TestRepositoryVolumesPreserveSplitFile(t *testing.T) {
	// One more source page than fits alongside the volume's front matter.
	count := maxPaperbackPages - BookClosingPages - bookFrontPages(1) + 1
	data := []byte(strings.Repeat("source\n", count*BookRows))
	pages, contents, err := PaginateFiles([]sourcepkg.SourceFile{{Name: "large.txt", Data: data}})
	if err != nil {
		t.Fatal(err)
	}
	volumes := planRepositoryVolumes(pages, contents, 0)
	if len(volumes) != 2 {
		t.Fatalf("got %d volumes, want 2", len(volumes))
	}
	var recovered []byte
	for _, volume := range volumes {
		if len(volume.pages)+bookFrontPages(len(volume.contents)) > maxPaperbackPages-BookClosingPages {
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
	selected := []sourcepkg.SourceFile{
		{Name: "main.go", Data: []byte("// SPDX-License-Identifier: MIT\n// Copyright 2026 Example Author\npackage main")},
		{Name: "vendor/kept/example.go", Data: []byte("package example")},
	}
	archive := append([]sourcepkg.SourceFile{
		{Name: "LICENSE", Data: []byte(testutilpkg.TestUnlicense)},
		{Name: "NOTICE", Data: []byte("Project attribution")},
		{Name: "vendor/kept/COPYING", Data: []byte("Included dependency attribution")},
		{Name: "vendor/omitted/LICENSE", Data: []byte("Unrelated appendix text")},
	}, selected...)
	appendix := RepositoryNotices(archive, selected).Appendix([]BookEntry{{Path: "main.go"}, {Path: "vendor/kept/example.go"}})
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
	sourcePages := maxPaperbackPages - BookClosingPages - bookFrontPages(1)
	volumes := planRepositoryVolumes(make([]sourcePage, sourcePages), []BookEntry{{pages: sourcePages}}, len(appendix))
	if len(volumes) != 2 {
		t.Fatalf("got %d volumes, want 2", len(volumes))
	}
	for _, volume := range volumes {
		if len(volume.pages)+bookFrontPages(len(volume.contents))+len(appendix) > maxPaperbackPages-BookClosingPages {
			t.Fatal("volume with notices exceeds the paperback limit")
		}
	}
}

func bookFrontPages(entries int) int {
	return bookFrontPagesForRows(2 * entries)
}

func planRepositoryVolumes(pages []sourcePage, contents []BookEntry, appendixPages int) []volumeLayout {
	return planVolumesWithReadme(pages, contents, appendixPages, false)
}

func planVolumesWithReadme(pages []sourcePage, contents []BookEntry, appendixPages int, repeat bool) []volumeLayout {
	return planVolumesWithNotices(pages, contents, repositoryNoticeIndex{root: make([]string, appendixPages*noticeRows)}, repeat)
}

func TestVolumeAppendixFollowsPrintedFiles(t *testing.T) {
	nested := "app/dialog/deep/file.go"
	unrelated := "other/file.go"
	archive := []sourcepkg.SourceFile{
		{Name: "LICENSE", Data: []byte("ROOT LICENSE TEXT")},
		{Name: "app/LICENSE", Data: []byte("PARENT LICENSE TEXT")},
		{Name: "app/dialog/LICENSE", Data: []byte("DIALOG LICENSE TEXT")},
		{Name: nested, Data: []byte("// Copyright DIALOG AUTHORS")},
		{Name: unrelated, Data: []byte("// Copyright OTHER AUTHORS")},
	}
	notices := RepositoryNotices(archive, archive[3:])
	contents := []BookEntry{
		{Path: unrelated, start: 0, pages: 796},
		{Path: nested, start: 796, pages: 802},
	}
	layouts := planVolumesWithNotices(make([]sourcePage, 1598), contents, notices, false)
	if len(layouts) < 3 {
		t.Fatalf("expected the nested file to span multiple volumes: %d", len(layouts))
	}
	var scopedVolumes, otherVolumes int
	for i, volume := range layouts {
		appendix := notices.Appendix(volume.contents)
		if len(volume.pages)+bookFrontPagesForRows(bookContentsRowCount(volume.contents))+len(appendix) > maxPaperbackPages-BookClosingPages {
			t.Fatalf("volume %d exceeds paperback page limit", i+1)
		}
		var dialogPrinted bool
		for _, entry := range volume.contents {
			dialogPrinted = dialogPrinted || entry.Path == nested
		}
		var body strings.Builder
		for _, page := range appendix {
			body.WriteString(strings.Join(page, "\n"))
		}
		if !strings.Contains(body.String(), "ROOT LICENSE TEXT") {
			t.Fatalf("volume %d omitted root license", i+1)
		}
		for _, marker := range []string{"PARENT LICENSE TEXT", "DIALOG LICENSE TEXT", "Copyright DIALOG AUTHORS"} {
			if strings.Contains(body.String(), marker) != dialogPrinted {
				t.Fatalf("volume %d incorrectly scoped %q", i+1, marker)
			}
		}
		if dialogPrinted {
			scopedVolumes++
		} else {
			otherVolumes++
		}
	}
	if scopedVolumes < 2 || otherVolumes < 1 {
		t.Fatalf("expected volumes with and without scoped content: %d scoped, %d other", scopedVolumes, otherVolumes)
	}
}
