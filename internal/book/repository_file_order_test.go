package book

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	sourcepkg "sourcebound/internal/source"
	testutilpkg "sourcebound/internal/testutil"
)

func TestLicenseNoticesThenReadmeInPDF(t *testing.T) {
	tool, err := exec.LookPath("pdftotext")
	if err != nil {
		t.Skip("pdftotext is not installed")
	}
	files := []sourcepkg.SourceFile{{Name: "LICENSE", Data: []byte("LICENSE_SOURCE_TOKEN")}, {Name: "README.md", Data: []byte("README_BODY_TOKEN")}, {Name: "main.go", Data: []byte("CODE_BODY_TOKEN")}}
	volumes, err := RenderRepositoryVolumes(context.Background(), files, &sourcepkg.RepositoryEdition{Repository: "test/readme"}, repositoryNoticeIndex{root: []string{"LICENSE_FRONT_TOKEN"}})
	if err != nil {
		t.Fatal(err)
	}
	{
		name, pdf := "interior", volumes[0].PrintInterior
		file := filepath.Join(t.TempDir(), name+".pdf")
		if err := os.WriteFile(file, pdf, 0600); err != nil {
			t.Fatal(err)
		}
		text, err := exec.Command(tool, file, "-").Output()
		if err != nil {
			t.Fatal(err)
		}
		body := string(text)
		license, readme, source := strings.Index(body, "LICENSE_FRONT_TOKEN"), strings.Index(body, "README_BODY_TOKEN"), strings.Index(body, "LICENSE_SOURCE_TOKEN")
		code := strings.Index(body, "CODE_BODY_TOKEN")
		if source < 0 || license <= source || readme <= license || code <= readme {
			t.Fatalf("%s PDF order incorrect: license=%d README=%d next source=%d", name, license, readme, source)
		}
	}
}

func TestReadmeFollowsRootLicenseAcrossVolumes(t *testing.T) {
	readme := []byte("# Project\nIntroduction\n")
	files := []sourcepkg.SourceFile{{Name: ".github/README.md", Data: []byte("Nested documentation")}, {Name: "LICENSE", Data: []byte(testutilpkg.TestUnlicense)}, {Name: "README.md", Data: readme}, {Name: "main.go", Data: []byte(strings.Repeat("source\n", maxPaperbackPages*BookRows))}}
	pages, contents, err := PaginateFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(contents) < 2 || contents[0].Path != "LICENSE" || contents[1].Path != "README.md" {
		t.Fatal("expected the root license followed by the root README")
	}
	readmeEntry := contents[1]
	readmePage := pages[readmeEntry.start]
	if readmeEntry.sha != sha256.Sum256(readme) || !bytes.Equal(readmePage.data, readme) {
		t.Fatal("root README checksum or page data changed")
	}
	if files[0].Name != ".github/README.md" {
		t.Fatal("pagination reordered caller's slice")
	}
	volumes := planRepositoryVolumes(pages, contents, 1)
	if len(volumes) < 2 {
		t.Fatal("expected multiple volumes")
	}
	firstVolume := volumes[0].contents
	if len(firstVolume) < 2 || firstVolume[0].Path != "LICENSE" || firstVolume[1].Path != "README.md" {
		t.Fatal("expected the root license followed by the root README in volume 1")
	}
	for _, volume := range volumes {
		if len(volume.pages)+bookFrontPages(len(volume.contents))+1 > maxPaperbackPages-BookClosingPages {
			t.Fatal("volume exceeds page limit")
		}
	}
	var recovered []byte
	for _, volume := range volumes {
		for _, page := range volume.pages {
			if page.fileID == readmePage.fileID {
				recovered = append(recovered, page.data...)
			}
		}
	}
	if !bytes.Equal(recovered, readme) {
		t.Fatal("README bytes changed")
	}
}

func TestReadmeSelection(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []sourcepkg.SourceFile
		first string
	}{
		{"case insensitive", []sourcepkg.SourceFile{{Name: "LICENSE", Data: nil}, {Name: "ReadMe.MD", Data: nil}}, "ReadMe.MD"},
		{"prefer markdown", []sourcepkg.SourceFile{{Name: "README.txt", Data: nil}, {Name: "README.md", Data: nil}}, "README.md"},
		{"plain README", []sourcepkg.SourceFile{{Name: "LICENSE", Data: nil}, {Name: "README", Data: nil}}, "README"},
		{"nested README only", []sourcepkg.SourceFile{{Name: "LICENSE", Data: nil}, {Name: "docs/README.md", Data: nil}}, "LICENSE"},
		{"no README", []sourcepkg.SourceFile{{Name: "LICENSE", Data: nil}, {Name: "main.go", Data: nil}}, "LICENSE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := readmeFirst(tc.files)[0].Name; got != tc.first {
				t.Fatalf("first %q, want %q", got, tc.first)
			}
		})
	}
}

func TestMissingLicenseRepeatsReadmeWithinVolumeBudget(t *testing.T) {
	readme := []byte("License terms in README\n")
	files := []sourcepkg.SourceFile{
		{Name: "pgp262si/readme.doc", Data: readme},
		{Name: "pgp262si/main.c", Data: []byte(strings.Repeat("source\n", maxPaperbackPages*BookRows*2))},
	}
	first := readmeIndex(files, true)
	if first != 0 {
		t.Fatalf("unexpected archive README index: %d", first)
	}
	pages, contents, err := PaginateFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	volumes := planVolumesWithReadme(pages, contents, 1, true)
	if len(volumes) < 2 {
		t.Fatal("expected multiple volumes")
	}
	var recovered []byte
	for _, v := range volumes {
		if v.contents[0].Path != files[0].Name || v.contents[0].start != 0 || !bytes.Equal(v.pages[0].data, readme) {
			t.Fatal("volume does not start with the complete README")
		}
		if v.contents[1].start != 1 || len(v.pages)+bookFrontPages(len(v.contents))+1 > maxPaperbackPages-BookClosingPages {
			t.Fatal("README offset or page budget is incorrect")
		}
		for _, p := range v.pages[1:] {
			recovered = append(recovered, p.data...)
		}
	}
	if !bytes.Equal(recovered, files[1].Data) {
		t.Fatal("source bytes changed during volume planning")
	}
}
