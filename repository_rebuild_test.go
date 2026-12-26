package main

import "testing"

func TestRebuildLicenseSettings(t *testing.T) {
	assessment := licenseAssessment{Status: licenseMissing}
	other := storedRecord{ID: "other", Status: "ready", SHA: "same", SourceFiles: 1, License: assessment, Reviewed: true, ReviewBasis: "Other approval", ReviewedAt: 200}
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
			r := storedRecord{ID: "original", Status: "running", SHA: "same", RebuildBackup: `"original message"`, Prefix: "old", Reviewed: tc.approved, ReviewAtCostOnly: tc.restricted, AtCost: tc.atCost}
			if tc.approved {
				r.ReviewBasis = "Written permission"
				r.ReviewedAt = 100
			}
			before := r
			err := finishRepositoryRender(&r, repositoryClaim{rebuild: true}, []repositoryVolume{{printPages: 64}}, tc.status, "", 1, 0, repositoryEdition{sha: tc.sha}, "", "[]", "new", assessment, []storedRecord{other})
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
				if r.Reviewed || r.ReviewAtCostOnly || r.ReviewBasis != "" || r.ReviewedAt != 0 || jobFromRecord(r).canDistribute(true) {
					t.Fatal("carried approval to changed source")
				}
			} else if r.Reviewed != before.Reviewed || r.ReviewAtCostOnly != before.ReviewAtCostOnly || r.ReviewBasis != before.ReviewBasis || r.ReviewedAt != before.ReviewedAt {
				t.Fatalf("review changed: %+v", r)
			}
		})
	}
}
