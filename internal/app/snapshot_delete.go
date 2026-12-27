package app

import (
	"errors"

	"net/http"

	"slices"

	apiv1 "sourcebound/api/v1"
	storepkg "sourcebound/internal/store"
)

const snapshotDeleting = "deleting"

func (jobs *application) deleteSnapshotHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	reviewURL := "/admin/licenses/" + id
	if !validOrderCredential(id) {
		http.NotFound(w, r)
		return
	}
	form := &apiv1.DeleteRequest{}
	if !jobs.parseAdminReviewForm(w, r, reviewURL+"/delete", form) {
		return
	}
	if form.ConfirmDelete != "yes" {
		http.Error(w, "Confirm that you want to delete the run and its PDFs.", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	err := jobs.store.Update(ctx, "snapshot", id, func(snapshot *storepkg.StoredRecord) error {
		if snapshot.Status != "ready" && snapshot.Status != snapshotDeleting {
			return storepkg.ErrConflict
		}
		snapshot.Status = snapshotDeleting
		return nil
	})
	if err != nil {
		writeJobError(w, err)
		return
	}
	// The version check in putOrder prevents new linked orders once deletion
	// has started. Use a consistent read to include orders created before it.
	quotes, hasOrders, err := jobs.store.SnapshotOrders(ctx, id)
	if err != nil {
		writeJobError(w, err)
		return
	}
	if hasOrders {
		err := jobs.store.Update(ctx, "snapshot", id, func(snapshot *storepkg.StoredRecord) error {
			if snapshot.Status != snapshotDeleting {
				return storepkg.ErrConflict
			}
			snapshot.Status = "ready"
			return nil
		})
		if err != nil {
			writeJobError(w, err)
			return
		}
		http.Error(w, "This run has an order or a checkout that has not been expired for at least one hour.", http.StatusConflict)
		return
	}
	if err := storepkg.DeleteSnapshotArtifacts(ctx, jobs.artifacts, "snapshots/"+id); err != nil {
		writeJobError(w, err)
		return
	}

	for _, quote := range quotes {
		if err := jobs.store.Delete(ctx, "order", quote); err != nil {
			writeJobError(w, err)
			return
		}
	}

	err = jobs.store.Update(ctx, "site", "featured", func(site *storepkg.StoredRecord) error {
		site.FeaturedIDs = slices.DeleteFunc(site.FeaturedIDs, func(featured string) bool { return featured == id })
		delete(site.FeaturedItemCopy, id)
		return nil
	})
	if err != nil && !errors.Is(err, storepkg.ErrNotFound) {
		writeJobError(w, err)
		return
	}
	err = jobs.store.Delete(ctx, "snapshot", id)
	if err != nil {
		writeJobError(w, err)
		return
	}
	http.Redirect(w, r, "/admin/licenses", http.StatusSeeOther)
}
