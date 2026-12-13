package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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

func TestLicenseReviewGatesDistribution(t *testing.T) {
	jobs, err := openRepositoryJobs(filepath.Join(t.TempDir(), "review.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.db.Close()
	jobs.enforceLicense = true
	jobs.adminPassword = "private-test-password-value"
	jobs.checkout = &checkoutConfig{amount: 2450}
	assessment, err := json.Marshal(licenseAssessment{Status: licenseCandidate, ID: "MIT", NoticesIncluded: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.db.Exec(`INSERT INTO repository_jobs (id, repository, status, license_assessment)
		VALUES ('snapshot', 'owner/repo', 'ready', ?)`, string(assessment)); err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.db.Exec(`
		INSERT INTO repository_volumes (repository_id, number, pages, pdf) VALUES ('snapshot', 1, 800, x'31');
		INSERT INTO repository_print_files (repository_id, number, pages, package_id, interior, cover)
		VALUES ('snapshot', 1, 800, ?, x'32', x'33');
	`, paperbackPackage); err != nil {
		t.Fatal(err)
	}
	handler := apiHandler(jobs)
	request := func(method, path string, admin bool, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost:8080"+path, strings.NewReader(body))
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Origin", "http://localhost:8080")
		}
		if admin {
			req.SetBasicAuth("admin", jobs.adminPassword)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	const volume = "/repositories/snapshot/volumes/1/pdf"
	const interior = "/repositories/snapshot/print-files/1/interior.pdf"
	for _, path := range []string{volume, interior} {
		if w := request(http.MethodGet, path, false, ""); w.Code != http.StatusForbidden {
			t.Fatalf("unreviewed PDF %s returned %d", path, w.Code)
		}
	}
	if w := request(http.MethodPost, "/repositories/snapshot/checkout", false, "selection=first"); w.Code != http.StatusForbidden {
		t.Fatalf("unreviewed checkout returned %d", w.Code)
	}
	if w := request(http.MethodGet, "/v1/repositories/snapshot", false, ""); strings.Contains(w.Body.String(), volume) ||
		!strings.Contains(w.Body.String(), `"licenseId":"MIT"`) && !strings.Contains(w.Body.String(), `"licenseId": "MIT"`) {
		t.Fatalf("unreviewed API metadata: %s", w.Body.String())
	}
	const review = "/admin/licenses/snapshot"
	if w := request(http.MethodGet, review+"/print-files/1/interior.pdf", false, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("private preview returned %d", w.Code)
	}
	if w := request(http.MethodGet, review+"/print-files/1/interior.pdf", true, ""); w.Code != http.StatusOK {
		t.Fatalf("authenticated preview returned %d: %s", w.Code, w.Body.String())
	}
	if w := request(http.MethodPost, review, true, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("unconfirmed approval returned %d", w.Code)
	}
	if w := request(http.MethodPost, review, true, "confirmed=yes"); w.Code != http.StatusSeeOther {
		t.Fatalf("approval returned %d: %s", w.Code, w.Body.String())
	}
	if w := request(http.MethodGet, volume, false, ""); w.Code != http.StatusOK {
		t.Fatalf("reviewed PDF returned %d", w.Code)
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
