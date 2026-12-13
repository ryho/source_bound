package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

func (jobs *repositoryJobs) repositoryAboutHTTP(w http.ResponseWriter, r *http.Request) {
	slug, err := githubRepositorySlug(r.URL.Query().Get("url"))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var metadata struct {
		Description string `json:"description"`
	}
	if err := readGitHubJSON(ctx, jobs.github, slug, &metadata); err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_ = json.NewEncoder(w).Encode(metadata)
}
