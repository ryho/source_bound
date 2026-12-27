package app

import (
	"context"
	"net/http"

	storepkg "sourcebound/internal/store"
)

type directArtifactDownloads interface {
	PublicDownloadURL(context.Context, string) (string, error)
}

// Authorization happens in the existing download handler before issuing a URL.
func (jobs *application) redirectArtifact(w http.ResponseWriter, r *http.Request, number int, name string) bool {
	storage, ok := jobs.artifacts.(directArtifactDownloads)
	if !ok {
		return false
	}
	snapshot, err := jobs.store.Get(r.Context(), "snapshot", r.PathValue("id"))
	if err != nil {
		writeJobError(w, err)
		return true
	}
	if snapshot.Status != "ready" || snapshot.Prefix == "" || number < 1 || number > len(snapshot.PrintPages) {
		writeJobError(w, storepkg.ErrNotFound)
		return true
	}
	location, err := storage.PublicDownloadURL(r.Context(), storepkg.ArtifactKey(snapshot.Prefix, number, name))
	if err != nil {
		writeJobError(w, err)
		return true
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, location, http.StatusSeeOther)
	return true
}
