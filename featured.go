package main

import (
	"context"
	_ "embed"
	"errors"
	"html/template"
	"log"
	"net/http"
	"slices"
	"strings"
	"unicode/utf16"
)

const featuredAdminPath = "/admin/featured"
const maxFeaturedPrints = 12

//go:embed web/featured.html
var featuredHTML string

var featuredTemplate = template.Must(template.New("featured").Parse(ordersHTML + featuredHTML))

type featuredPrint struct {
	featuredCopy
	ID            string `json:"id"`
	Repository    string `json:"repository"`
	RepositoryURL string `json:"repositoryUrl"`
	Edition       string `json:"edition"`
	Volumes       int    `json:"volumes"`
	Available     bool   `json:"-"`
}

func featuredFromSnapshot(record storedRecord) featuredPrint {
	edition := "Source edition"
	if record.Options.Mode == fullEdition {
		edition = "Full repository"
	}
	return featuredPrint{
		ID: record.ID, Repository: record.Repository, RepositoryURL: repositorySourceURL(record.Repository),
		Edition: edition, Volumes: len(record.PrintPages),
		Available: record.Status == "ready" && len(record.PrintPages) > 0 && jobFromRecord(record).canDistribute(true),
	}
}

type featuredCopy struct {
	Title       string `json:"title,omitempty"`
	Subtitle    string `json:"subtitle,omitempty"`
	Description string `json:"description,omitempty"`
}

func (jobs *repositoryJobs) featuredSettings(ctx context.Context) (storedRecord, error) {
	selection, err := jobs.store.get(ctx, "site", "featured")
	if errors.Is(err, errNotFound) {
		return storedRecord{}, nil
	}
	return selection, err
}

func (jobs *repositoryJobs) featuredPrints(ctx context.Context, selection storedRecord, includeUnavailable bool) ([]featuredPrint, error) {
	result := make([]featuredPrint, 0)
	for _, id := range selection.FeaturedIDs {
		record, err := jobs.store.get(ctx, "snapshot", id)
		if errors.Is(err, errNotFound) {
			if includeUnavailable {
				result = append(result, featuredPrint{ID: id, Repository: "Snapshot unavailable", featuredCopy: selection.FeaturedItemCopy[id]})
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		print := featuredFromSnapshot(record)
		print.featuredCopy = selection.FeaturedItemCopy[id]
		if print.Available || includeUnavailable {
			result = append(result, print)
		}
	}
	return result, nil
}

func (jobs *repositoryJobs) featuredPrintsHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	selection, err := jobs.featuredSettings(ctx)
	if err != nil {
		writeJobError(w, err)
		return
	}
	prints, err := jobs.featuredPrints(ctx, selection, false)
	if err != nil {
		writeJobError(w, err)
		return
	}
	writeFrontendJSON(w, prints)
}

func (jobs *repositoryJobs) featuredAdminHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	selection, err := jobs.featuredSettings(ctx)
	if err != nil {
		writeJobError(w, err)
		return
	}
	featured, err := jobs.featuredPrints(ctx, selection, true)
	if err != nil {
		writeJobError(w, err)
		return
	}
	snapshots, err := jobs.store.list(ctx, "snapshot")
	if err != nil {
		writeJobError(w, err)
		return
	}
	chosen := make(map[string]bool, len(featured))
	for _, print := range featured {
		chosen[print.ID] = true
	}
	var available []featuredPrint
	for i := len(snapshots) - 1; i >= 0 && len(available) < 100; i-- {
		if print := featuredFromSnapshot(snapshots[i]); print.Available && !chosen[print.ID] {
			available = append(available, print)
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if err := featuredTemplate.ExecuteTemplate(w, "featured-admin", struct {
		Featured, Available []featuredPrint
		Token               string
		Full                bool
	}{featured, available, jobs.adminReviewToken(featuredAdminPath), len(featured) >= maxFeaturedPrints}); err != nil {
		// A rendering error after headers have been sent cannot be written as JSON.
		log.Printf("render featured prints admin: %v", err)
	}
}

func (jobs *repositoryJobs) updateFeaturedHTTP(w http.ResponseWriter, r *http.Request) {
	if !jobs.parseAdminReviewForm(w, r, featuredAdminPath) {
		return
	}
	ctx := r.Context()
	id, action := r.PostForm.Get("snapshot"), r.PostForm.Get("action")
	switch action {
	case "add":
		record, err := jobs.store.get(ctx, "snapshot", id)
		if err != nil {
			writeJobError(w, err)
			return
		}
		if !featuredFromSnapshot(record).Available {
			http.Error(w, "Choose a ready print run approved for distribution.", http.StatusConflict)
			return
		}
	case "copy":
	case "remove", "up", "down":
	default:
		http.Error(w, "Unknown featured print action.", http.StatusBadRequest)
		return
	}
	var copy featuredCopy
	if action == "copy" {
		copy = featuredCopy{
			Title:       strings.TrimSpace(r.PostForm.Get("title")),
			Subtitle:    strings.TrimSpace(r.PostForm.Get("subtitle")),
			Description: strings.TrimSpace(r.PostForm.Get("description")),
		}
		if len(utf16.Encode([]rune(copy.Title))) > 120 || len(utf16.Encode([]rune(copy.Subtitle))) > 200 || len(utf16.Encode([]rune(copy.Description))) > 2000 {
			http.Error(w, "Featured print text exceeds the field limits.", http.StatusBadRequest)
			return
		}
	}
	if action == "add" {
		selection, err := jobs.featuredSettings(ctx)
		if err == nil && selection.ID == "" {
			err = jobs.store.put(ctx, &storedRecord{ID: "featured", Kind: "site"})
		}
		if err != nil && !errors.Is(err, errConflict) {
			writeJobError(w, err)
			return
		}
	}
	if err := jobs.store.update(ctx, "site", "featured", func(record *storedRecord) error {
		idx := slices.Index(record.FeaturedIDs, id)
		switch action {
		case "copy":
			if idx < 0 {
				return errNotFound
			}
			if copy == (featuredCopy{}) {
				delete(record.FeaturedItemCopy, id)
			} else {
				if record.FeaturedItemCopy == nil {
					record.FeaturedItemCopy = make(map[string]featuredCopy)
				}
				record.FeaturedItemCopy[id] = copy
			}
		case "add":
			if idx >= 0 {
				return nil
			}
			if len(record.FeaturedIDs) >= maxFeaturedPrints {
				return errConflict
			}
			record.FeaturedIDs = append(record.FeaturedIDs, id)
		case "remove":
			if idx >= 0 {
				record.FeaturedIDs = slices.Delete(record.FeaturedIDs, idx, idx+1)
				delete(record.FeaturedItemCopy, id)
			}
		case "up":
			if idx > 0 {
				record.FeaturedIDs[idx-1], record.FeaturedIDs[idx] = record.FeaturedIDs[idx], record.FeaturedIDs[idx-1]
			}
		case "down":
			if idx >= 0 && idx+1 < len(record.FeaturedIDs) {
				record.FeaturedIDs[idx], record.FeaturedIDs[idx+1] = record.FeaturedIDs[idx+1], record.FeaturedIDs[idx]
			}
		}
		return nil
	}); errors.Is(err, errConflict) {
		http.Error(w, "Unable to save featured prints. The collection supports up to 12 books.", http.StatusConflict)
		return
	} else if err != nil {
		writeJobError(w, err)
		return
	}
	http.Redirect(w, r, featuredAdminPath, http.StatusSeeOther)
}
