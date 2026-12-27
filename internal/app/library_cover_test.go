package app

import (
	"bytes"
	"encoding/json"
	"fmt"

	"net/http"
	"net/http/httptest"
	"os"

	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	apiv1 "sourcebound/api/v1"

	coverpkg "sourcebound/internal/cover"
	editionpkg "sourcebound/internal/edition"
	snapshotpkg "sourcebound/internal/snapshot"

	storepkg "sourcebound/internal/store"
)

func TestLibraryColorSelection(t *testing.T) {
	var defaults editionpkg.EditionOptions
	if err := defaults.Validate("Ryho/Source_Bound"); err != nil || defaults.CoverColor != "aubergine" {
		t.Fatal(err, defaults)
	}
	if defaults.CoverColor != coverpkg.ProjectCoverColor("ryho/source_bound") {
		t.Fatal("repository casing changed the color")
	}
	seen := map[string]bool{}
	for i := range 128 {
		color := coverpkg.ProjectCoverColor(fmt.Sprintf("https://example.org/project-%d.zip", i))
		if _, ok := coverpkg.CoverColors[color]; !ok {
			t.Fatalf("unknown project color %q", color)
		}
		seen[color] = true
	}
	if len(seen) != len(coverpkg.CoverColors) {
		t.Fatalf("incomplete project palette: %v", seen)
	}
	if len(coverpkg.CoverColors) != 8 {
		t.Fatal("unexpected palette")
	}
	ui, err := os.ReadFile("../../site/covers.js")
	if err != nil {
		t.Fatal(err)
	}
	for name, color := range coverpkg.CoverColors {
		if !bytes.Contains(ui, []byte(name+": [")) || !bytes.Contains(ui, fmt.Appendf(nil, "#%06x", color)) {
			t.Errorf("missing swatch %s", name)
		}
		var request apiv1.SubmitRepository
		if err := protojson.Unmarshal(fmt.Appendf(nil, `{"coverColor":%q}`, name), &request); err != nil {
			t.Fatal(err)
		}
		options := editionpkg.EditionOptions{CoverColor: request.GetCoverColor()}
		if err := options.Validate("ryho/source_bound"); err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(options)
		if err != nil {
			t.Fatal(err)
		}
		var saved storepkg.StoredRecord
		if err := json.Unmarshal(data, &saved.Options); err != nil {
			t.Fatal(err)
		}
		if got := snapshotpkg.JobFromRecord(saved).APIMessage().GetCoverColor(); got != name {
			t.Errorf("color %q became %q", name, got)
		}
	}
	req := httptest.NewRequest("POST", "/v1/snapshots", strings.NewReader(`{"repositoryUrl":"https://github.com/test/example","coverColor":"unknown"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	new(application).submitHTTP(w, req)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "unknown cover color") {
		t.Fatal(w.Code, w.Body)
	}
}
