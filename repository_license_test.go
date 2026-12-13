package main

import (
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
