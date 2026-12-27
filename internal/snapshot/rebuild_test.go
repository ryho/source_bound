package snapshot

import (
	"testing"

	bookpkg "sourcebound/internal/book"
	licensepkg "sourcebound/internal/license"
	sourcepkg "sourcebound/internal/source"
	storepkg "sourcebound/internal/store"
)

func TestRebuildLicenseSettings(t *testing.T) {
	assessment := licensepkg.LicenseAssessment{Status: licensepkg.LicenseMissing}
	other := storepkg.StoredRecord{ID: "other", Status: "ready", SHA: "same", SourceFiles: 1, License: assessment, Reviewed: true, ReviewBasis: "Other approval", ReviewedAt: 200}
	for _, tc := range []struct {
		name                         string
		approved, restricted, atCost bool
		sha, status                  string
	}{
		{"standard", true, false, false, "same", "ready"},
		{"restricted", true, true, true, "same", "ready"},
		{"voluntary at cost", true, false, true, "same", "ready"},
		{"pending", false, false, false, "same", "ready"},
		{"failed", true, true, true, "", "failed"},
		{"changed ZIP", true, true, true, "different", "ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := storepkg.StoredRecord{ID: "original", Status: "running", SHA: "same", RebuildBackup: `"original message"`, Prefix: "old", Reviewed: tc.approved, ReviewAtCostOnly: tc.restricted, AtCost: tc.atCost}
			if tc.approved {
				r.ReviewBasis = "Written permission"
				r.ReviewedAt = 100
			}
			before := r
			err := FinishRepositoryRender(&r, Claim{Rebuild: true}, []bookpkg.RepositoryVolume{{PrintPages: 64}}, tc.status, "", 1, 0, sourcepkg.RepositoryEdition{Sha: tc.sha}, "", "[]", "new", assessment, []storepkg.StoredRecord{other})
			if err != nil {
				t.Fatal(err)
			}
			if r.Status != "ready" || r.RebuildBackup != "" || r.AtCost != before.AtCost {
				t.Fatalf("unexpected rebuild state: %+v", r)
			}
			if tc.status == "failed" {
				if r.Prefix != "old" || r.Message != "original message" || r.SHA != "same" {
					t.Fatal("old files not restored")
				}
			} else if r.Prefix != "new" || r.SHA != tc.sha || len(r.PrintPages) != 1 || r.PrintPages[0] != 64 {
				t.Fatal("new files not saved")
			}
			if tc.sha == "different" {
				if r.Reviewed || r.ReviewAtCostOnly || r.ReviewBasis != "" || r.ReviewedAt != 0 || JobFromRecord(r).CanDistribute(true) {
					t.Fatal("carried approval to changed source")
				}
			} else if r.Reviewed != before.Reviewed || r.ReviewAtCostOnly != before.ReviewAtCostOnly || r.ReviewBasis != before.ReviewBasis || r.ReviewedAt != before.ReviewedAt {
				t.Fatalf("review changed: %+v", r)
			}
		})
	}
}

func TestRebuildBookTitle(t *testing.T) {
	for status, want := range map[string]string{"ready": "New title", "failed": "Old title"} {
		r := storepkg.StoredRecord{Status: "running", RebuildBackup: `"original"`}
		r.Options.BookTitle = "Old title"
		r.Options.PendingTitle = "New title"
		err := FinishRepositoryRender(&r, Claim{Rebuild: true}, nil, status, "", 0, 0, sourcepkg.RepositoryEdition{BookTitle: "New title"}, "", "[]", "", licensepkg.LicenseAssessment{}, nil)
		if err != nil || r.Options.BookTitle != want || r.Options.PendingTitle != "" {
			t.Errorf("%s: options %+v, error %v", status, r.Options, err)
		}
	}
}
