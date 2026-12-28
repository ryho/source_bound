package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	apiv1 "sourcebound/api/v1"
	emailpkg "sourcebound/internal/email"
	snapshotpkg "sourcebound/internal/snapshot"
	storepkg "sourcebound/internal/store"
)

func approvalSender() string {
	if os.Getenv("SOURCEBOUND_PUBLIC_URL") == "" {
		return ""
	}
	return os.Getenv("SOURCEBOUND_ORDER_EMAIL_FROM")
}

func (jobs *application) requestApprovalEmailHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if approvalSender() == "" {
		writeAPIError(w, http.StatusServiceUnavailable, "Approval notifications are temporarily unavailable.")
		return
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != strings.TrimRight(os.Getenv("SOURCEBOUND_PUBLIC_URL"), "/")) {
		writeAPIError(w, http.StatusForbidden, "Request a notification from the Source Bound snapshot page.")
		return
	}
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2048))
	var form apiv1.ApprovalEmailRequest
	if err != nil || kind != "application/json" || protojson.Unmarshal(body, &form) != nil {
		writeAPIError(w, http.StatusBadRequest, "Invalid notification request.")
		return
	}
	email := strings.TrimSpace(form.Email)
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email || len(email) > 254 || strings.ContainsAny(email, "\r\n") {
		writeAPIError(w, http.StatusBadRequest, "Enter one valid email address.")
		return
	}
	ctx := r.Context()
	retry, err := jobs.store.ReserveRateLimit(ctx, "approval-email-limit", storepkg.RateLimitSource(r.RemoteAddr), time.Now(), 5, 100)
	if err != nil {
		writeJobError(w, err)
		return
	}
	if retry > 0 {
		writeAPIError(w, http.StatusTooManyRequests, "Too many requests. Please try again later.")
		return
	}
	id := r.PathValue("id")
	err = jobs.store.Update(ctx, "snapshot", id, func(r *storepkg.StoredRecord) error {
		if r.Status != "ready" || len(r.PrintPages) == 0 || snapshotpkg.JobFromRecord(*r).CanDistribute(jobs.enforceLicense) {
			return storepkg.ErrConflict
		}
		for saved := range r.ApprovalEmails {
			if strings.EqualFold(saved, email) {
				return nil
			}
		}
		if len(r.ApprovalEmails) >= 100 {
			return storepkg.ErrConflict
		}
		if r.ApprovalEmails == nil {
			r.ApprovalEmails = map[string]int64{}
		}
		r.ApprovalEmails[email] = 0
		return nil
	})
	if errors.Is(err, storepkg.ErrConflict) {
		writeAPIError(w, http.StatusConflict, "Notifications are unavailable for this snapshot. Refresh the page to check its status.")
		return
	}
	if err != nil {
		writeJobError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Claim one recipient at a time. The stream picks up remaining requests
// independently, and scheduled refresh retries expired claims.
func (jobs *application) sendApprovalEmail(ctx context.Context, id string, send func(context.Context, string, string, string, string, string) error) error {
	sender := approvalSender()
	if sender == "" {
		return nil
	}
	var recipient string
	var book approvalBook
	var lease int64
	err := jobs.store.Update(ctx, "snapshot", id, func(r *storepkg.StoredRecord) error {
		if r.PendingEmail() == "" {
			return storepkg.ErrConflict
		}
		now := time.Now()
		for email, until := range r.ApprovalEmails {
			if until > now.Unix() {
				continue
			}
			recipient = email
			lease = now.Add(2 * time.Minute).Unix()
			r.ApprovalEmails[email] = lease
			book.Title = r.Options.BookTitle
			if book.Title == "" {
				book.Title = r.Repository
			}
			book.Volumes = len(r.PrintPages)
			book.Pages = 0
			for _, pages := range r.PrintPages {
				book.Pages += pages
			}
			return nil
		}
		return storepkg.ErrConflict
	})
	if errors.Is(err, storepkg.ErrConflict) {
		return nil
	}
	if err != nil {
		return err
	}
	book.Link = strings.TrimRight(os.Getenv("SOURCEBOUND_PUBLIC_URL"), "/") + snapshotpkg.SnapshotPageURL(id)
	subject := "Your Source Bound book is ready"
	plain, markup, err := book.render()
	if err != nil {
		return err
	}
	if err := send(ctx, sender, recipient, subject, plain, markup); err != nil {
		return err
	}
	return jobs.store.Update(ctx, "snapshot", id, func(r *storepkg.StoredRecord) error {
		if r.ApprovalEmails[recipient] != lease {
			return storepkg.ErrConflict
		}
		delete(r.ApprovalEmails, recipient)
		return nil
	})
}

type approvalBook struct {
	Title, Link    string
	Volumes, Pages int
}

func (book approvalBook) render() (string, string, error) {
	volume := "volumes"
	if book.Volumes == 1 {
		volume = "volume"
	}
	details := fmt.Sprintf("%d %s · %d pages", book.Volumes, volume, book.Pages)
	return emailpkg.Message{
		Heading: "Your book is ready",
		Intro:   "Thanks for waiting. I’ve approved the license for this edition.",
		Title:   book.Title, Details: details,
		Body:   "You can now download the PDFs or order a printed copy.",
		Button: "View book and PDFs", Link: book.Link,
		Footer: "You asked to hear when this book was approved. This is a one-time notification.",
	}.Render()
}
