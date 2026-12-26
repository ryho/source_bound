package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLicenseNoticesThenReadmeInPDF(t *testing.T) {
	tool, err := exec.LookPath("pdftotext")
	if err != nil {
		t.Skip("pdftotext is not installed")
	}
	files := []sourceFile{{"LICENSE", []byte("LICENSE_SOURCE_TOKEN")}, {"README.md", []byte("README_BODY_TOKEN")}, {"main.go", []byte("CODE_BODY_TOKEN")}}
	volumes, err := renderRepositoryVolumes(context.Background(), files, &repositoryEdition{repository: "test/readme"}, repositoryNoticeIndex{root: []string{"LICENSE_FRONT_TOKEN"}})
	if err != nil {
		t.Fatal(err)
	}
	{
		name, pdf := "interior", volumes[0].printInterior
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
	files := []sourceFile{{".github/README.md", []byte("Nested documentation")}, {"LICENSE", []byte(testUnlicense)}, {"README.md", readme}, {"main.go", []byte(strings.Repeat("source\n", maxPaperbackPages*bookRows))}}
	pages, contents, err := paginateFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	if len(contents) < 2 || contents[0].path != "LICENSE" || contents[1].path != "README.md" {
		t.Fatal("expected the root license followed by the root README")
	}
	readmeEntry := contents[1]
	readmePage := pages[readmeEntry.start]
	if readmeEntry.sha != sha256.Sum256(readme) || !bytes.Equal(readmePage.data, readme) {
		t.Fatal("root README checksum or page data changed")
	}
	if files[0].name != ".github/README.md" {
		t.Fatal("pagination reordered caller's slice")
	}
	volumes := planRepositoryVolumes(pages, contents, 1)
	if len(volumes) < 2 {
		t.Fatal("expected multiple volumes")
	}
	firstVolume := volumes[0].contents
	if len(firstVolume) < 2 || firstVolume[0].path != "LICENSE" || firstVolume[1].path != "README.md" {
		t.Fatal("expected the root license followed by the root README in volume 1")
	}
	for _, volume := range volumes {
		if len(volume.pages)+bookFrontPages(len(volume.contents))+1 > maxPaperbackPages - bookClosingPages {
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
		files []sourceFile
		first string
	}{
		{"case insensitive", []sourceFile{{"LICENSE", nil}, {"ReadMe.MD", nil}}, "ReadMe.MD"},
		{"prefer markdown", []sourceFile{{"README.txt", nil}, {"README.md", nil}}, "README.md"},
		{"plain README", []sourceFile{{"LICENSE", nil}, {"README", nil}}, "README"},
		{"nested README only", []sourceFile{{"LICENSE", nil}, {"docs/README.md", nil}}, "LICENSE"},
		{"no README", []sourceFile{{"LICENSE", nil}, {"main.go", nil}}, "LICENSE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := readmeFirst(tc.files)[0].name; got != tc.first {
				t.Fatalf("first %q, want %q", got, tc.first)
			}
		})
	}
}

func TestMissingLicenseRepeatsReadmeWithinVolumeBudget(t *testing.T) {
	readme := []byte("License terms in README\n")
	files := []sourceFile{
		{"pgp262si/readme.doc", readme},
		{"pgp262si/main.c", []byte(strings.Repeat("source\n", maxPaperbackPages*bookRows*2))},
	}
	first := readmeIndex(files, true)
	if first != 0 {
		t.Fatalf("unexpected archive README index: %d", first)
	}
	pages, contents, err := paginateFiles(files)
	if err != nil {
		t.Fatal(err)
	}
	volumes := planVolumesWithReadme(pages, contents, 1, true)
	if len(volumes) < 2 {
		t.Fatal("expected multiple volumes")
	}
	var recovered []byte
	for _, v := range volumes {
		if v.contents[0].path != files[0].name || v.contents[0].start != 0 || !bytes.Equal(v.pages[0].data, readme) {
			t.Fatal("volume does not start with the complete README")
		}
		if v.contents[1].start != 1 || len(v.pages)+bookFrontPages(len(v.contents))+1 > maxPaperbackPages - bookClosingPages {
			t.Fatal("README offset or page budget is incorrect")
		}
		for _, p := range v.pages[1:] {
			recovered = append(recovered, p.data...)
		}
	}
	if !bytes.Equal(recovered, files[1].data) {
		t.Fatal("source bytes changed during volume planning")
	}
}
