package cover_test

import (
	"math/cmplx"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/signintech/gopdf"

	bookpkg "sourcebound/internal/book"
	coverpkg "sourcebound/internal/cover"
	sourcepkg "sourcebound/internal/source"
)

func TestLibraryOrnamentSequence(t *testing.T) {
	families := map[string]bool{}
	patterns := map[string]bool{}
	for i := 1; i <= 24; i++ {
		o := coverpkg.MakeOrnament("owner/project", "revision", i)
		if i <= 8 && families[o.Name] {
			t.Fatal("family repeated", i)
		}
		families[o.Name] = true
		path := o.SvgPath()
		if patterns[path] || path == "" || path != coverpkg.MakeOrnament("owner/project", "revision", i).SvgPath() {
			t.Fatal("duplicate or unstable ornament", i)
		}
		patterns[path] = true
		for _, c := range o.Curves {
			for _, p := range c {
				if cmplx.IsNaN(p) || real(p) > 1.001 || real(p) < -1.001 || imag(p) > 1.001 || imag(p) < -1.001 {
					t.Fatal("curve outside frame", p)
				}
			}
		}
	}
	if patterns[coverpkg.MakeOrnament("another/project", "revision", 1).SvgPath()] || patterns[coverpkg.MakeOrnament("owner/project", "other", 1).SvgPath()] {
		t.Fatal("seed ignored")
	}
}

func TestLibraryCoverAndTitle(t *testing.T) {
	e := sourcepkg.RepositoryEdition{Repository: "demo/project", Sha: strings.Repeat("ab", 20), CoverColor: "burgundy"}
	single, err := coverpkg.RenderPaperbackCover(e, 1, 1, 320)
	if err != nil {
		t.Fatal(err)
	}
	multi, err := coverpkg.RenderPaperbackCover(e, 4, 9, 320)
	if err != nil {
		t.Fatal(err)
	}
	hard, err := coverpkg.WrapHardcover(multi, 320, gopdf.Rect{W: 1420, H: 918}, e.Repository, 4, 9, e.CoverColor)
	if err != nil {
		t.Fatal(err)
	}
	pages, contents, err := bookpkg.PaginateFiles([]sourcepkg.SourceFile{{Name: "example.go", Data: []byte("package main")}})
	if err != nil {
		t.Fatal(err)
	}
	interior, err := bookpkg.RenderPages(pages, contents, &e, 4, 9, 0, 9, nil)
	if err != nil {
		t.Fatal(err)
	}
	tool, err := exec.LookPath("pdftotext")
	if err != nil {
		t.Skip("pdftotext unavailable")
	}
	for name, pdf := range map[string][]byte{"single": single, "multi": multi, "hard": hard, "interior": interior} {
		file := filepath.Join(t.TempDir(), name+".pdf")
		if err := os.WriteFile(file, pdf, 0600); err != nil {
			t.Fatal(err)
		}
		data, err := exec.Command(tool, "-raw", file, "-").Output()
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(strings.Fields(string(data)), " ")
		if name == "interior" {
			leaves := strings.Split(string(data), "")
			if len(leaves) < 7 {
				t.Fatalf("expected at least seven pages, got %d", len(leaves))
			}
			for i, want := range []string{"No permission is required to turn the page.", "The contributors to this project.", "In 1995, MIT Press", "Scan calibration", "Table of contents", "example.go", "To a Future Reader"} {
				if !strings.Contains(leaves[i], want) {
					t.Errorf("page %d missing %q", i+1, want)
				}
			}
			if !strings.Contains(leaves[6], "Liberation Serif") {
				t.Error("closing page missing typesetting credits")
			}
		} else if !strings.Contains(text, "Software deserves the freedom of the printed word.") || !strings.Contains(text, "verify their checksums") {
			t.Errorf("%s missing mission or recovery instructions", name)
		}
		if name == "single" {
			if strings.Contains(text, "Volume") || strings.Contains(text, "Vol.") {
				t.Errorf("unexpected numbering: %s", text)
			}
			continue
		}
		for _, want := range []string{coverpkg.MakeOrnament(e.Repository, e.Sha, 4).Name, "Volume IV of IX", e.Sha} {
			if !strings.Contains(text, want) {
				t.Errorf("%s missing %q: %s", name, want, text)
			}
		}
	}
}
