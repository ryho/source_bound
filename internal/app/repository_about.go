package app

import (
	"context"
	"net/http"
	"time"

	apiv1 "sourcebound/api/v1"
	sourcepkg "sourcebound/internal/source"
)

func (jobs *application) repositoryAboutHTTP(w http.ResponseWriter, r *http.Request) {
	slug, err := sourcepkg.GithubRepositorySlug(r.URL.Query().Get("url"))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var metadata apiv1.RepositoryAbout
	if err := sourcepkg.ReadGitHubJSON(ctx, jobs.github, slug, &metadata); err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeProtoJSON(w, http.StatusOK, &metadata)
}
