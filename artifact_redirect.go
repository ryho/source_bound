package main

import (
	"context"
	"net/http"
)

func (r storedRecord) downloadArtifactName() string {
	if r.PrintOnly {
		return "interior"
	}
	return "download"
}

type directArtifactDownloads interface {
	publicDownloadURL(context.Context, string) (string, error)
}

// Authorization happens in the existing download handler before issuing a URL.
func (jobs *repositoryJobs) redirectArtifact(w http.ResponseWriter, r *http.Request, number int, name string, single bool) bool {
	storage, ok := jobs.artifacts.(directArtifactDownloads)
	if !ok {
		return false
	}
	snapshot, err := jobs.store.get(r.Context(), "snapshot", r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return true
	}
	count := len(snapshot.Pages)
	if name != "download" {
		count = len(snapshot.PrintPages)
	}
	if snapshot.Status != "ready" || snapshot.Prefix == "" || number < 1 || number > count || (single && count != 1) {
		writeJobError(w, errNotFound)
		return true
	}
	if name == "download" {
		name = snapshot.downloadArtifactName()
	}
	location, err := storage.publicDownloadURL(r.Context(), artifactKey(snapshot.Prefix, number, name))
	if err != nil {
		writeJobError(w, err)
		return true
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, location, http.StatusSeeOther)
	return true
}
