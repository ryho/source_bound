package app

import (
	"fmt"
	"net/http"
	"strconv"

	coverpkg "sourcebound/internal/cover"
	storepkg "sourcebound/internal/store"
)

func (jobs *application) downloadPrintFileHTTP(w http.ResponseWriter, r *http.Request) {
	if jobs.allowDistributionHTTP(w, r) {
		jobs.servePrintFile(w, r)
	}
}

func (jobs *application) servePrintFile(w http.ResponseWriter, r *http.Request) {
	number, err := strconv.Atoi(r.PathValue("number"))
	file := r.PathValue("file")
	if err != nil || number < 1 || (file != "interior.pdf" && file != "cover.pdf" && file != coverpkg.HardcoverCoverName+".pdf") {
		writeJobError(w, storepkg.ErrNotFound)
		return
	}
	name := "interior"
	if file == "cover.pdf" {
		name = "cover"
	}
	if file == coverpkg.HardcoverCoverName+".pdf" {
		name = coverpkg.HardcoverCoverName
	}
	if jobs.redirectArtifact(w, r, number, name) {
		return
	}
	var data []byte
	if name == coverpkg.HardcoverCoverName {
		snapshot, e := jobs.store.Get(r.Context(), "snapshot", r.PathValue("id"))
		err = e
		if err == nil {
			if number > len(snapshot.PrintPages) || snapshot.Status != "ready" {
				err = storepkg.ErrNotFound
			} else {
				data, err = jobs.snapshots().ReadArtifact(r.Context(), snapshot.Prefix, number, name, nil)
			}
		}
	} else {
		_, data, err = jobs.snapshots().RepositoryPrintFile(r.Context(), r.PathValue("id"), number, file == "cover.pdf")
	}
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeFileResponse(w, "application/pdf", fmt.Sprintf("volume-%d-%s", number, file), data)
}
