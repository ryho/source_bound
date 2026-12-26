package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/cmplx"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/signintech/gopdf"
	"google.golang.org/protobuf/encoding/protojson"
	apiv1 "sourcebound/api/v1"
)

func TestLibraryColorSelection(t *testing.T) {
	var defaults editionOptions
	if err := defaults.validate("Ryho/Source_Bound"); err != nil || defaults.CoverColor != "aubergine" {
		t.Fatal(err, defaults)
	}
	if defaults.CoverColor != projectCoverColor("ryho/source_bound") {
		t.Fatal("repository casing changed the color")
	}
	seen := map[string]bool{}
	for i := range 128 {
		color := projectCoverColor(fmt.Sprintf("https://example.org/project-%d.zip", i))
		if _, ok := coverColors[color]; !ok {
			t.Fatalf("unknown project color %q", color)
		}
		seen[color] = true
	}
	if len(seen) != len(coverColors) {
		t.Fatalf("incomplete project palette: %v", seen)
	}
	if len(coverColors) != 8 {
		t.Fatal("unexpected palette")
	}
	ui, err := os.ReadFile("site/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for name, color := range coverColors {
		if !bytes.Contains(ui, []byte(name+": [")) || !bytes.Contains(ui, fmt.Appendf(nil, "#%06x", color)) {
			t.Errorf("missing swatch %s", name)
		}
		var request apiv1.SubmitRepository
		if err := protojson.Unmarshal(fmt.Appendf(nil, `{"coverColor":%q}`, name), &request); err != nil {
			t.Fatal(err)
		}
		options := editionOptions{CoverColor: request.GetCoverColor()}
		if err := options.validate("ryho/source_bound"); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(options)
		if err != nil {
			t.Fatal(err)
		}
		var saved storedRecord
		if err := json.Unmarshal(data, &saved.Options); err != nil {
			t.Fatal(err)
		}
		if got := jobFromRecord(saved).apiMessage().GetCoverColor(); got != name {
			t.Errorf("color %q became %q", name, got)
		}
	}
	req := httptest.NewRequest("POST", "/v1/repositories", strings.NewReader(`{"repositoryUrl":"https://github.com/test/example","coverColor":"unknown"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	new(repositoryJobs).submitHTTP(w, req)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "unknown cover color") {
		t.Fatal(w.Code, w.Body)
	}
}

func TestLibraryOrnamentSequence(t *testing.T) {
	families := map[string]bool{}
	patterns := map[string]bool{}
	for i := 1; i <= 24; i++ {
		o := makeOrnament("owner/project", "revision", i)
		if i <= 8 && families[o.name] {
			t.Fatal("family repeated", i)
		}
		families[o.name] = true
		path := o.svgPath()
		if patterns[path] || path == "" || path != makeOrnament("owner/project", "revision", i).svgPath() {
			t.Fatal("duplicate or unstable ornament", i)
		}
		patterns[path] = true
		for _, c := range o.curves {
			for _, p := range c {
				if cmplx.IsNaN(p) || real(p) > 1.001 || real(p) < -1.001 || imag(p) > 1.001 || imag(p) < -1.001 {
					t.Fatal("curve outside frame", p)
				}
			}
		}
	}
	if patterns[makeOrnament("another/project", "revision", 1).svgPath()] || patterns[makeOrnament("owner/project", "other", 1).svgPath()] {
		t.Fatal("seed ignored")
	}
}

func TestLibraryCoverAndTitle(t *testing.T) {
	e := repositoryEdition{repository: "demo/project", sha: strings.Repeat("ab", 20), coverColor: "burgundy"}
	single, err := renderPaperbackCover(e, 1, 1, 320)
	if err != nil {
		t.Fatal(err)
	}
	multi, err := renderPaperbackCover(e, 4, 9, 320)
	if err != nil {
		t.Fatal(err)
	}
	hard, err := wrapHardcover(multi, 320, gopdf.Rect{W: 1420, H: 918}, e.repository, 4, 9, e.coverColor)
	if err != nil {
		t.Fatal(err)
	}
	pages, contents, err := paginateFiles([]sourceFile{{"example.go", []byte("package main")}})
	if err != nil {
		t.Fatal(err)
	}
	interior, err := renderPages(pages, contents, &e, 4, 9, 0, 9, nil)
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
		for _, want := range []string{makeOrnament(e.repository, e.sha, 4).name, "Volume IV of IX", e.sha} {
			if !strings.Contains(text, want) {
				t.Errorf("%s missing %q: %s", name, want, text)
			}
		}
	}
}
