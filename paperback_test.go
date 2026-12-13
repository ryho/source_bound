package main

import (
	"bytes"
	"crypto/md5"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestPaperbackPrintFiles(t *testing.T) {
	for pages, want := range map[int]float64{32: 1252, 796: 1375, 800: 1376} {
		if size := paperbackCoverSize(pages); size.W != want || size.H != 810 {
			t.Fatalf("%d pages: unexpected cover size %+v", pages, size)
		}
	}
	ctx := t.Context()
	edition := repositoryEdition{repository: "owner/repo"}
	volumes, err := renderRepositoryVolumes(ctx, []sourceFile{{name: "sample.go", data: []byte("package main\n")}}, &edition, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(volumes) != 1 || volumes[0].printPages != 32 || volumes[0].pages >= volumes[0].printPages {
		t.Fatalf("unexpected download or print page counts")
	}
	jobs, err := openRepositoryJobs(filepath.Join(t.TempDir(), "print-files.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.db.Close()
	job, err := jobs.create(ctx, edition, editionOptions{Mode: fullEdition})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := jobs.claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := jobs.saveRepositoryVolumes(ctx, claim, volumes, "ready", "", 1, 0, edition, "", "[]", "", licenseAssessment{}); err != nil {
		t.Fatal(err)
	}
	lulu := &luluConfig{artifactOrigin: "https://print.example.test", packageID: paperbackPackage}
	jobs.checkout = &checkoutConfig{lulu: lulu}
	savedJob, err := jobs.find(ctx, job.id)
	if err != nil || !lulu.supports(savedJob) {
		t.Fatalf("generated print files unavailable: %v", err)
	}
	if _, err := jobs.db.ExecContext(ctx, `INSERT INTO print_orders (id, repository_id, amount_cents) VALUES ('order', ?, 2450)`, job.id); err != nil {
		t.Fatal(err)
	}
	items, err := jobs.luluOrderItems(ctx, "order", job.id)
	if err != nil || len(items) != 1 {
		t.Fatalf("unexpected Lulu items: %v, %v", items, err)
	}
	base := printFilePath(job.id, 1)
	got := items[0].Printable
	if got.PackageID != paperbackPackage || got.Cover.URL != lulu.artifactOrigin+base+"/cover.pdf" ||
		got.Interior.URL != lulu.artifactOrigin+base+"/interior.pdf" || got.Interior.MD5 != fmt.Sprintf("%x", md5.Sum(volumes[0].printInterior)) {
		t.Fatalf("Lulu item did not use stored production files: %+v", got)
	}
	handler := apiHandler(jobs)
	for name, expected := range map[string][]byte{"interior.pdf": volumes[0].printInterior, "cover.pdf": volumes[0].printCover} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, base+"/"+name, nil))
		if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), expected) {
			t.Fatalf("download did not match stored %s", name)
		}
	}
}
