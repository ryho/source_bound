package license_test

import (
	"os"
	"strings"
	"testing"

	bookpkg "sourcebound/internal/book"
	licensepkg "sourcebound/internal/license"
	snapshotpkg "sourcebound/internal/snapshot"
	sourcepkg "sourcebound/internal/source"
	testutilpkg "sourcebound/internal/testutil"
)

func TestAssessRepositoryLicense(t *testing.T) {
	root := sourcepkg.SourceFile{Name: "LICENSE", Data: []byte(testutilpkg.TestUnlicense)}
	main := sourcepkg.SourceFile{Name: "main.go", Data: []byte("// SPDX-License-Identifier: Unlicense\npackage main")}
	nested := sourcepkg.SourceFile{Name: "vendor/example/LICENSE", Data: []byte("third party terms")}
	vendored := sourcepkg.SourceFile{Name: "vendor/example/example.go", Data: []byte("package example")}
	mixed := sourcepkg.SourceFile{Name: "main.go", Data: []byte("// SPDX-License-Identifier: Unlicense OR GPL-3.0-only\npackage main")}
	for _, tc := range []struct {
		name           string
		files, printed []sourcepkg.SourceFile
		status, id     string
	}{
		{"allowlist", []sourcepkg.SourceFile{root, main}, []sourcepkg.SourceFile{root, main}, licensepkg.LicenseCandidate, "Unlicense"},
		{"excluded third party", []sourcepkg.SourceFile{root, main, nested, vendored}, []sourcepkg.SourceFile{root, main}, licensepkg.LicenseCandidate, "Unlicense"},
		{"in-scope third party", []sourcepkg.SourceFile{root, main, nested, vendored}, []sourcepkg.SourceFile{root, main, vendored}, licensepkg.LicenseReview, "Unlicense"},
		{"mixed header", []sourcepkg.SourceFile{root, mixed}, []sourcepkg.SourceFile{root, mixed}, licensepkg.LicenseReview, "Unlicense"},
		{"missing notice", []sourcepkg.SourceFile{root, main, {Name: "NOTICE", Data: []byte("Notice")}}, []sourcepkg.SourceFile{root, main}, licensepkg.LicenseReview, "Unlicense"},
		{"missing root", []sourcepkg.SourceFile{main}, []sourcepkg.SourceFile{main}, licensepkg.LicenseMissing, ""},
		{"unknown terms", []sourcepkg.SourceFile{{Name: "LICENSE", Data: []byte("All rights reserved.")}}, nil, licensepkg.LicenseReview, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := licensepkg.AssessRepositoryLicense(tc.files, tc.printed)
			if got.Status != tc.status || got.ID != tc.id {
				t.Fatalf("assessment: %+v; want %s %s", got, tc.status, tc.id)
			}
		})
	}
}

func TestAutomaticLicenseApprovalRequiresVerifiedNoticeAppendix(t *testing.T) {
	const zeroBSD = `Permission to use, copy, modify, and/or distribute this software for
any purpose with or without fee is hereby granted.

THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL
WARRANTIES WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES
OF MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE
FOR ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY
DAMAGES WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER IN
AN ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING OUT
OF OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.`
	mitnc, err := os.ReadFile("MITNC-1.0.txt")
	if err != nil {
		t.Fatal(err)
	}
	for id, text := range map[string]string{"LicenseRef-MITNC-1.0": strings.Replace(string(mitnc), "2026 The Shop", "2025 Example Authors", 1), "Unlicense": testutilpkg.TestUnlicense, "0BSD": zeroBSD} {
		t.Run(id, func(t *testing.T) {
			root := sourcepkg.SourceFile{Name: "LICENSE", Data: []byte(text)}
			files := []sourcepkg.SourceFile{root, {Name: "main.go", Data: []byte("package main\n")}}
			assessment := licensepkg.AssessRepositoryLicense(files, files)
			if assessment.ID != id || assessment.AutoApproved() {
				t.Fatalf("unexpected assessment before rendering: %+v", assessment)
			}
			assessment.NoticesIncluded = true
			job := snapshotpkg.Job{License: assessment}
			if !job.CanDistribute(true) || job.LicenseStatus() != licensepkg.LicenseAutoApproved {
				t.Fatalf("clean %s was not automatically approved: %+v", id, assessment)
			}
			modified := sourcepkg.SourceFile{Name: "LICENSE", Data: []byte(text + "\nAdditional condition: commercial print distribution is forbidden without written permission.")}
			mixed := licensepkg.AssessRepositoryLicense([]sourcepkg.SourceFile{modified}, []sourcepkg.SourceFile{modified})
			mixed.NoticesIncluded = true
			if mixed.AutoApproved() {
				t.Fatal("modified terms were automatically approved")
			}
		})
	}
}

func TestMITLicenseHeadings(t *testing.T) {
	const mit = `(The MIT License)

Copyright (c) 2026 Example Authors

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.`
	for _, test := range []struct {
		text     string
		approved bool
	}{
		{mit, true},
		{strings.Replace(mit, "(The MIT License)", "MIT License", 1), true},
		{strings.Replace(mit, "(The MIT License)", "  ###  ( MIT   License )  \r", 1), true},
		{strings.Replace(mit, "(The MIT License)", "MIT License — noncommercial use only", 1), false},
		{strings.Replace(mit, "(The MIT License)", "ISC License", 1), false},
		{mit + "\nAdditional condition: commercial redistribution requires written permission.", false},
		{"Commercial redistribution is forbidden.\n" + mit, false},
	} {
		files := []sourcepkg.SourceFile{{Name: "LICENSE", Data: []byte(test.text)}}
		assessment := licensepkg.AssessRepositoryLicense(files, files)
		if len(assessment.RootFiles) != 1 || len(assessment.RootFiles[0].Unmatched) == 0 {
			t.Fatalf("expected unmatched license excerpts: %+v", assessment.RootFiles)
		}
		if test.text == mit && assessment.RootFiles[0].Unmatched[0] != "(The MIT License)" {
			t.Fatalf("unexpected unmatched heading: %q", assessment.RootFiles[0].Unmatched)
		}
		assessment.NoticesIncluded = true
		if assessment.AutoApproved() != test.approved {
			t.Fatalf("expected automatic approval %t, got %+v", test.approved, assessment)
		}
	}
}

const testISC = `(ISC License)

Copyright (c) 2026 Example Authors

Permission to use, copy, modify, and/or distribute this software for any
purpose with or without fee is hereby granted, provided that the above
copyright notice and this permission notice appear in all copies.

THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES
WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF
MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR
ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER IN AN
ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING OUT OF
OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.`

func TestISCLicenseHeading(t *testing.T) {
	for _, heading := range []string{"ISC License", "  (ISC License)  "} {
		files := []sourcepkg.SourceFile{{Name: "LICENSE", Data: []byte(strings.Replace(testISC, "(ISC License)", heading, 1))}}
		assessment := licensepkg.AssessRepositoryLicense(files, files)
		assessment.NoticesIncluded = true
		if assessment.ID != "ISC" || !assessment.AutoApproved() {
			t.Fatalf("ISC heading %q was not approved: %+v", heading, assessment)
		}
	}
}

func TestScopedNestedLicenseAutoApproval(t *testing.T) {
	root := sourcepkg.SourceFile{Name: "LICENSE", Data: []byte(testutilpkg.TestUnlicense)}
	nested := sourcepkg.SourceFile{Name: "app/LICENSE", Data: []byte(testISC)}
	code := sourcepkg.SourceFile{Name: "app/dialog/main.go", Data: []byte("// SPDX-License-Identifier: ISC\npackage dialog")}
	for _, tc := range []struct {
		name     string
		extra    []sourcepkg.SourceFile
		approved bool
	}{
		{"verified nested license", nil, true},
		{"conflicting file declaration", []sourcepkg.SourceFile{{Name: "app/other.go", Data: []byte("// SPDX-License-Identifier: Unlicense")}}, false},
		{"ambiguous scope", []sourcepkg.SourceFile{{Name: "app/LICENSE-alt", Data: []byte(testutilpkg.TestUnlicense)}}, false},
		{"modified nested terms", []sourcepkg.SourceFile{{Name: "app/dialog/LICENSE", Data: []byte(testISC + "\nCommercial distribution is prohibited.")}}, false},
		{"unknown nested notice", []sourcepkg.SourceFile{{Name: "app/NOTICE", Data: []byte("Additional terms apply.")}}, false},
		{"narrower allowed scope", []sourcepkg.SourceFile{
			{Name: "app/other/LICENSE", Data: []byte(testutilpkg.TestUnlicense)},
			{Name: "app/other/main.go", Data: []byte("// SPDX-License-Identifier: Unlicense")},
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive := append([]sourcepkg.SourceFile{root, nested, code}, tc.extra...)
			selected := append([]sourcepkg.SourceFile{root, code}, tc.extra...)
			result := licensepkg.AssessRepositoryLicense(archive, selected)
			if result.AutoApproved() {
				t.Fatal("approved before confirming notices were printed")
			}
			appendix := bookpkg.RepositoryNotices(archive, selected).Appendix([]bookpkg.BookEntry{{Path: code.Name}})
			var text strings.Builder
			for _, page := range appendix {
				text.WriteString(strings.Join(page, "\n"))
			}
			if !strings.Contains(text.String(), "app/LICENSE") || !strings.Contains(text.String(), "2026 Example Authors") {
				t.Fatal("appendix omitted the scoped license or copyright")
			}
			result.NoticesIncluded = len(appendix) > 0
			if result.AutoApproved() != tc.approved {
				t.Fatalf("auto approval = %t, want %t: %+v", result.AutoApproved(), tc.approved, result)
			}
		})
	}
}

func TestGCCCopyingFileNames(t *testing.T) {
	for _, name := range []string{"COPYING", "COPYING.LIB", "COPYING.RUNTIME", "COPYING3", "COPYING3.LIB"} {
		if license, _ := licensepkg.LegalFile(name); !license {
			t.Errorf("%s was not recognized as a license file", name)
		}
	}
	if license, _ := licensepkg.LegalFile("copyingguide.md"); license {
		t.Error("unrelated file identified as a license")
	}
}
