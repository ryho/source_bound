package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"unicode/utf16"

	apiv1 "sourcebound/api/v1"
	editionpkg "sourcebound/internal/edition"
	snapshotpkg "sourcebound/internal/snapshot"
	sourcepkg "sourcebound/internal/source"
	storepkg "sourcebound/internal/store"
	"sourcebound/web"
)

const featuredAdminPath = "/admin/featured"

const maxFeaturedPrints = 12

var featuredTemplate = template.Must(template.New("featured").Parse(web.OrdersHTML + web.FeaturedHTML))

type featuredCoverEntry struct {
	id      string
	version int64
	preview *apiv1.CoverPreview
}

type featuredCoverCache struct {
	mu      sync.Mutex
	entries [maxFeaturedPrints]featuredCoverEntry
	next    int
}

func (cache *featuredCoverCache) preview(record storepkg.StoredRecord) *apiv1.CoverPreview {
	cache.mu.Lock()
	defer cache.mu.Unlock()

	slot := cache.next
	for i, entry := range cache.entries {
		if entry.id == record.ID {
			if entry.version == record.Version {
				return entry.preview
			}
			slot = i
			break
		}
	}
	preview := snapshotpkg.JobFromRecord(record).FrontCover()
	cache.entries[slot] = featuredCoverEntry{id: record.ID, version: record.Version, preview: preview}
	if slot == cache.next {
		cache.next = (cache.next + 1) % len(cache.entries)
	}
	return preview
}

type featuredPrint struct {
	storepkg.FeaturedCopy
	ID            string
	Repository    string
	RepositoryURL string
	SHA           string
	Edition       string
	Volumes       int
	Available     bool
	CoverPreview  *apiv1.CoverPreview
}

func featuredFromSnapshot(record storepkg.StoredRecord) featuredPrint {
	edition := "Source edition"
	if record.Options.Mode == editionpkg.FullEdition {
		edition = "Full repository"
	}
	return featuredPrint{
		ID: record.ID, SHA: record.SHA, Repository: record.Repository, RepositoryURL: sourcepkg.RepositorySourceURL(record.Repository),
		Edition: edition, Volumes: len(record.PrintPages),
		Available: record.Status == "ready" && len(record.PrintPages) > 0 && snapshotpkg.JobFromRecord(record).CanDistribute(true),
	}
}

func (jobs *application) featuredSettings(ctx context.Context) (storepkg.StoredRecord, error) {
	selection, err := jobs.store.Get(ctx, "site", "featured")
	if errors.Is(err, storepkg.ErrNotFound) {
		return storepkg.StoredRecord{}, nil
	}
	return selection, err
}

func (jobs *application) featuredPrints(ctx context.Context, selection storepkg.StoredRecord, includeUnavailable, includeCovers bool) ([]featuredPrint, error) {
	result := make([]featuredPrint, 0)
	for _, id := range selection.FeaturedIDs {
		record, err := jobs.store.Get(ctx, "snapshot", id)
		if errors.Is(err, storepkg.ErrNotFound) {
			if includeUnavailable {
				result = append(result, featuredPrint{ID: id, Repository: "Snapshot unavailable", FeaturedCopy: selection.FeaturedItemCopy[id]})
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		print := featuredFromSnapshot(record)
		print.FeaturedCopy = selection.FeaturedItemCopy[id]
		if print.Available && includeCovers {
			print.CoverPreview = jobs.featuredCovers.preview(record)
		}
		if print.Available || includeUnavailable {
			result = append(result, print)
		}
	}
	return result, nil
}

func (jobs *application) featuredPrintsHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	selection, err := jobs.featuredSettings(ctx)
	if err != nil {
		writeJobError(w, err)
		return
	}
	prints, err := jobs.featuredPrints(ctx, selection, false, r.URL.Query().Get("covers") == "true")
	if err != nil {
		writeJobError(w, err)
		return
	}
	result := &apiv1.FeaturedBooks{}
	for _, p := range prints {
		result.Prints = append(result.Prints, &apiv1.FeaturedBook{Id: p.ID, Repository: p.Repository, RepositoryUrl: p.RepositoryURL, Edition: p.Edition, Volumes: int32(p.Volumes), Title: p.Title, Subtitle: p.Subtitle, Description: p.Description, CoverPreview: p.CoverPreview})
	}
	writeFrontendJSON(w, result)
}

func (jobs *application) featuredAdminHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	selection, err := jobs.featuredSettings(ctx)
	if err != nil {
		writeJobError(w, err)
		return
	}
	featured, err := jobs.featuredPrints(ctx, selection, true, false)
	if err != nil {
		writeJobError(w, err)
		return
	}
	snapshots, err := jobs.store.List(ctx, "snapshot")
	if err != nil {
		writeJobError(w, err)
		return
	}
	books := make([]featuredBookJSON, 0, len(featured))
	for _, print := range featured {
		books = append(books, featuredBookJSON{Link: print.RepositoryURL, SHA: print.SHA, Snapshot: print.ID, FeaturedCopy: print.FeaturedCopy})
	}
	data, err := json.MarshalIndent(books, "", "  ")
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
		Token, BooksJSON    string
		Full                bool
	}{featured, available, jobs.adminReviewToken(featuredAdminPath), string(data), len(featured) >= maxFeaturedPrints}); err != nil {
		// A rendering error after headers have been sent cannot be written as JSON.
		log.Printf("render featured prints admin: %v", err)
	}
}

func (jobs *application) updateFeaturedHTTP(w http.ResponseWriter, r *http.Request) {
	form := &apiv1.FeaturedRequest{}
	if !jobs.parseAdminReviewForm(w, r, featuredAdminPath, form) {
		return
	}
	ctx := r.Context()
	id, action := form.Snapshot, form.Action
	var imported storepkg.StoredRecord
	switch action {
	case "import":
		snapshots, err := jobs.store.List(ctx, "snapshot")
		if err != nil {
			writeJobError(w, err)
			return
		}
		imported, err = importFeatured(r.PostForm.Get("books"), snapshots)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	case "add":
		record, err := jobs.store.Get(ctx, "snapshot", id)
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
	var copy storepkg.FeaturedCopy
	if action == "copy" {
		copy = storepkg.FeaturedCopy{
			Title:       strings.TrimSpace(form.Title),
			Subtitle:    strings.TrimSpace(form.Subtitle),
			Description: strings.TrimSpace(form.Description),
		}
		if !validFeaturedCopy(copy) {
			http.Error(w, "Featured print text exceeds the field limits.", http.StatusBadRequest)
			return
		}
	}
	if action == "add" || action == "import" {
		selection, err := jobs.featuredSettings(ctx)
		if err == nil && selection.ID == "" {
			err = jobs.store.Put(ctx, &storepkg.StoredRecord{ID: "featured", Kind: "site"})
		}
		if err != nil && !errors.Is(err, storepkg.ErrConflict) {
			writeJobError(w, err)
			return
		}
	}
	if err := jobs.store.Update(ctx, "site", "featured", func(record *storepkg.StoredRecord) error {
		idx := slices.Index(record.FeaturedIDs, id)
		switch action {
		case "import":
			record.FeaturedIDs = imported.FeaturedIDs
			record.FeaturedItemCopy = imported.FeaturedItemCopy
		case "copy":
			if idx < 0 {
				return storepkg.ErrNotFound
			}
			if copy == (storepkg.FeaturedCopy{}) {
				delete(record.FeaturedItemCopy, id)
			} else {
				if record.FeaturedItemCopy == nil {
					record.FeaturedItemCopy = make(map[string]storepkg.FeaturedCopy)
				}
				record.FeaturedItemCopy[id] = copy
			}
		case "add":
			if idx >= 0 {
				return nil
			}
			if len(record.FeaturedIDs) >= maxFeaturedPrints {
				return storepkg.ErrConflict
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
	}); errors.Is(err, storepkg.ErrConflict) {
		http.Error(w, "Unable to save featured prints. The collection supports up to 12 books.", http.StatusConflict)
		return
	} else if err != nil {
		writeJobError(w, err)
		return
	}
	http.Redirect(w, r, featuredAdminPath, http.StatusSeeOther)
}

type featuredBookJSON struct {
	Link     string `json:"link"`
	SHA      string `json:"sha"`
	Snapshot string `json:"snapshot,omitempty"`
	storepkg.FeaturedCopy
}

func validFeaturedCopy(copy storepkg.FeaturedCopy) bool {
	return !(len(utf16.Encode([]rune(copy.Title))) > 120 || len(utf16.Encode([]rune(copy.Subtitle))) > 200 || len(utf16.Encode([]rune(copy.Description))) > 2000)
}

func importFeatured(input string, snapshots []storepkg.StoredRecord) (storepkg.StoredRecord, error) {
	var books []featuredBookJSON
	decoder := json.NewDecoder(strings.NewReader(input))
	decoder.DisallowUnknownFields()
	if !json.Valid([]byte(input)) || decoder.Decode(&books) != nil || books == nil {
		return storepkg.StoredRecord{}, errors.New("Enter a JSON array of books with link, sha, and optional snapshot, title, subtitle and description.")
	}
	if len(books) > maxFeaturedPrints {
		return storepkg.StoredRecord{}, errors.New("Choose up to 12 books.")
	}
	result := storepkg.StoredRecord{FeaturedItemCopy: make(map[string]storepkg.FeaturedCopy)}
	for i, book := range books {
		if book.Link == "" || book.SHA == "" || !validFeaturedCopy(book.FeaturedCopy) {
			return storepkg.StoredRecord{}, fmt.Errorf("Book %d needs a link and SHA. Title, subtitle and description are limited to 120, 200 and 2000 characters.", i+1)
		}
		var id string
		for _, record := range snapshots {
			if book.Snapshot != "" && book.Snapshot != record.ID || !strings.EqualFold(record.SHA, book.SHA) || sourcepkg.RepositorySourceURL(record.Repository) != book.Link || !featuredFromSnapshot(record).Available {
				continue
			}
			if id != "" {
				return storepkg.StoredRecord{}, fmt.Errorf("Book %d matches multiple editions. Include the snapshot ID.", i+1)
			}
			id = record.ID
		}
		if id == "" {
			return storepkg.StoredRecord{}, fmt.Errorf("Book %d has no matching approved snapshot. Check the link, SHA and snapshot ID.", i+1)
		}
		if slices.Contains(result.FeaturedIDs, id) {
			return storepkg.StoredRecord{}, fmt.Errorf("Book %d repeats a snapshot.", i+1)
		}
		result.FeaturedIDs = append(result.FeaturedIDs, id)
		result.FeaturedItemCopy[id] = book.FeaturedCopy
	}
	return result, nil
}
