package main

import (
	"context"
	"database/sql"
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
	var repository, prefix string
	var data []byte
	err := jobs.db.QueryRowContext(ctx, `
		SELECT repository_jobs.repository, repository_jobs.artifact_prefix, repository_print_files.`+column+`
		FROM repository_print_files JOIN repository_jobs ON repository_jobs.id = repository_print_files.repository_id
		WHERE repository_id = ? AND number = ? AND package_id = ? AND status = 'ready'`,
		id, number, paperbackPackage).Scan(&repository, &prefix, &data)
	if err != nil {
		return "", nil, err
	}
	data, err = jobs.readArtifact(ctx, prefix, number, column, data)
	return repository, data, err
}

func (jobs *repositoryJobs) downloadPrintFileHTTP(w http.ResponseWriter, r *http.Request) {
	if jobs.allowDistributionHTTP(w, r) {
		jobs.servePrintFile(w, r)
	}
}

func (jobs *repositoryJobs) servePrintFile(w http.ResponseWriter, r *http.Request) {
	number, err := strconv.Atoi(r.PathValue("number"))
	file := r.PathValue("file")
	if err != nil || number < 1 || (file != "interior.pdf" && file != "cover.pdf") {
		writeJobError(w, sql.ErrNoRows)
		return
	}
	_, data, err := jobs.repositoryPrintFile(r.Context(), r.PathValue("id"), number, file == "cover.pdf")
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeFileResponse(w, "application/pdf", fmt.Sprintf("volume-%d-%s", number, file), data)
}
