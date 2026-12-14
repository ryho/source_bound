package main

import (
	"context"

	"fmt"
	"net/http"
	"strconv"
)

func printFilePath(snapshot string, number int) string {
	return fmt.Sprintf("/repositories/%s/print-files/%d", snapshot, number)
}

func (jobs *repositoryJobs) repositoryPrintFile(ctx context.Context, id string, number int, cover bool) (string, []byte, error) {
	column := "interior"
	if cover {
		column = "cover"
	}
	r, err := jobs.store.get(ctx, "snapshot", id)
	if err != nil {
		return "", nil, err
	}
	if r.Status != "ready" || number < 1 || number > len(r.PrintPages) {
		return "", nil, errNotFound
	}
	data, err := jobs.readArtifact(ctx, r.Prefix, number, column, nil)
	return r.Repository, data, err
}

func (jobs *repositoryJobs) downloadPrintFileHTTP(w http.ResponseWriter, r *http.Request) {
	if jobs.allowDistributionHTTP(w, r) {
		jobs.servePrintFile(w, r)
	}
}

func (jobs *repositoryJobs) servePrintFile(w http.ResponseWriter, r *http.Request) {
	number, err := strconv.Atoi(r.PathValue("number"))
	file := r.PathValue("file")
	if err != nil || number < 1 || (file != "interior.pdf" && file != "cover.pdf" && file != hardcoverCoverName+".pdf") {
		writeJobError(w, errNotFound)
		return
	}
	name := "interior"
	if file == "cover.pdf" {
		name = "cover"
	}
	if file == hardcoverCoverName+".pdf" {
		name = hardcoverCoverName
	}
	if jobs.redirectArtifact(w, r, number, name, false) {
		return
	}
	var data []byte
	if name == hardcoverCoverName {
		snapshot, e := jobs.store.get(r.Context(), "snapshot", r.PathValue("id"))
		err = e
		if err == nil {
			if number > len(snapshot.PrintPages) || snapshot.Status != "ready" {
				err = errNotFound
			} else {
				data, err = jobs.readArtifact(r.Context(), snapshot.Prefix, number, name, nil)
			}
		}
	} else {
		_, data, err = jobs.repositoryPrintFile(r.Context(), r.PathValue("id"), number, file == "cover.pdf")
	}
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeFileResponse(w, "application/pdf", fmt.Sprintf("volume-%d-%s", number, file), data)
}
