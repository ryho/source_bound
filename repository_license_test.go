package main

import (
	"strings"
	"testing"
)

const testUnlicense = `This is free and unencumbered software released into the public domain.

Anyone is free to copy, modify, publish, use, compile, sell, or
distribute this software, either in source code form or as a compiled
binary, for any purpose, commercial or non-commercial, and by any
means.

In jurisdictions that recognize copyright laws, the author or authors
of this software dedicate any and all copyright interest in the
software to the public domain. We make this dedication for the benefit
of the public at large and to the detriment of our heirs and
successors. We intend this dedication to be an overt act of
relinquishment in perpetuity of all present and future rights to this
software under copyright law.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND,
EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF
MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT.
IN NO EVENT SHALL THE AUTHORS BE LIABLE FOR ANY CLAIM, DAMAGES OR
OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE,
ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR
OTHER DEALINGS IN THE SOFTWARE.

For more information, please refer to <https://unlicense.org/>
`

func TestAssessRepositoryLicense(t *testing.T) {
	root := sourceFile{"LICENSE", []byte(testUnlicense)}
	main := sourceFile{"main.go", []byte("// SPDX-License-Identifier: Unlicense\npackage main")}
	nested := sourceFile{"vendor/example/LICENSE", []byte("third party terms")}
	vendored := sourceFile{"vendor/example/example.go", []byte("package example")}
	mixed := sourceFile{"main.go", []byte("// SPDX-License-Identifier: Unlicense OR GPL-3.0-only\npackage main")}
	for _, tc := range []struct {
		name           string
		files, printed []sourceFile
		status, id     string
	}{
		{"allowlist", []sourceFile{root, main}, []sourceFile{root, main}, licenseCandidate, "Unlicense"},
		{"excluded third party", []sourceFile{root, main, nested, vendored}, []sourceFile{root, main}, licenseCandidate, "Unlicense"},
		{"in-scope third party", []sourceFile{root, main, nested, vendored}, []sourceFile{root, main, vendored}, licenseReview, "Unlicense"},
		{"mixed header", []sourceFile{root, mixed}, []sourceFile{root, mixed}, licenseReview, "Unlicense"},
		{"missing notice", []sourceFile{root, main, {"NOTICE", []byte("Notice")}}, []sourceFile{root, main}, licenseReview, "Unlicense"},
		{"missing root", []sourceFile{main}, []sourceFile{main}, licenseMissing, ""},
		{"unknown terms", []sourceFile{{"LICENSE", []byte("All rights reserved.")}}, nil, licenseReview, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := assessRepositoryLicense(tc.files, tc.printed)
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
	for id, text := range map[string]string{"Unlicense": testUnlicense, "0BSD": zeroBSD} {
		t.Run(id, func(t *testing.T) {
			root := sourceFile{"LICENSE", []byte(text)}
			files := []sourceFile{root, {"main.go", []byte("package main\n")}}
			assessment := assessRepositoryLicense(files, files)
			if assessment.ID != id || assessment.autoApproved() {
				t.Fatalf("unexpected assessment before rendering: %+v", assessment)
			}
			assessment.NoticesIncluded = true
			job := repositoryJob{license: assessment}
			if !job.canDistribute(true) || job.licenseStatus() != licenseAutoApproved {
				t.Fatalf("clean %s was not automatically approved: %+v", id, assessment)
			}
			modified := sourceFile{"LICENSE", []byte(text + "\nAdditional condition: commercial print distribution is forbidden without written permission.")}
			mixed := assessRepositoryLicense([]sourceFile{modified}, []sourceFile{modified})
			mixed.NoticesIncluded = true
			if mixed.autoApproved() {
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
		files := []sourceFile{{"LICENSE", []byte(test.text)}}
		assessment := assessRepositoryLicense(files, files)
		if len(assessment.RootFiles) != 1 || len(assessment.RootFiles[0].Unmatched) == 0 {
			t.Fatalf("expected unmatched license excerpts: %+v", assessment.RootFiles)
		}
		if test.text == mit && assessment.RootFiles[0].Unmatched[0] != "(The MIT License)" {
			t.Fatalf("unexpected unmatched heading: %q", assessment.RootFiles[0].Unmatched)
		}
		assessment.NoticesIncluded = true
		if assessment.autoApproved() != test.approved {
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
		files := []sourceFile{{"LICENSE", []byte(strings.Replace(testISC, "(ISC License)", heading, 1))}}
		assessment := assessRepositoryLicense(files, files)
		assessment.NoticesIncluded = true
		if assessment.ID != "ISC" || !assessment.autoApproved() {
			t.Fatalf("ISC heading %q was not approved: %+v", heading, assessment)
		}
	}
}

func TestScopedNestedLicenseAutoApproval(t *testing.T) {
	root := sourceFile{"LICENSE", []byte(testUnlicense)}
	nested := sourceFile{"app/LICENSE", []byte(testISC)}
	code := sourceFile{"app/dialog/main.go", []byte("// SPDX-License-Identifier: ISC\npackage dialog")}
	for _, tc := range []struct {
		name     string
		extra    []sourceFile
		approved bool
	}{
		{"verified nested license", nil, true},
		{"conflicting file declaration", []sourceFile{{"app/other.go", []byte("// SPDX-License-Identifier: Unlicense")}}, false},
		{"ambiguous scope", []sourceFile{{"app/LICENSE-alt", []byte(testUnlicense)}}, false},
		{"modified nested terms", []sourceFile{{"app/dialog/LICENSE", []byte(testISC + "\nCommercial distribution is prohibited.")}}, false},
		{"unknown nested notice", []sourceFile{{"app/NOTICE", []byte("Additional terms apply.")}}, false},
		{"narrower allowed scope", []sourceFile{
			{"app/other/LICENSE", []byte(testUnlicense)},
			{"app/other/main.go", []byte("// SPDX-License-Identifier: Unlicense")},
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive := append([]sourceFile{root, nested, code}, tc.extra...)
			selected := append([]sourceFile{root, code}, tc.extra...)
			result := assessRepositoryLicense(archive, selected)
			if result.autoApproved() {
				t.Fatal("approved before confirming notices were printed")
			}
			appendix := repositoryNotices(archive, selected).appendix([]bookEntry{{path: code.name}})
			var text strings.Builder
			for _, page := range appendix {
				text.WriteString(strings.Join(page, "\n"))
			}
			if !strings.Contains(text.String(), "app/LICENSE") || !strings.Contains(text.String(), "2026 Example Authors") {
				t.Fatal("appendix omitted the scoped license or copyright")
			}
			result.NoticesIncluded = len(appendix) > 0
			if result.autoApproved() != tc.approved {
				t.Fatalf("auto approval = %t, want %t: %+v", result.autoApproved(), tc.approved, result)
			}
		})
	}
}

func TestGCCCopyingFileNames(t *testing.T) {
	for _, name := range []string{"COPYING", "COPYING.LIB", "COPYING.RUNTIME", "COPYING3", "COPYING3.LIB"} {
		if license, _ := legalFile(name); !license {
			t.Errorf("%s was not recognized as a license file", name)
		}
	}
	if license, _ := legalFile("copyingguide.md"); license {
		t.Error("unrelated file identified as a license")
	}
}
