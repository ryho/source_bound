package app

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/mail"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protojson"

	apiv1 "sourcebound/api/v1"
	awspkg "sourcebound/internal/aws"
	storepkg "sourcebound/internal/store"
)

func (jobs *application) contactHTTP(w http.ResponseWriter, r *http.Request) {
	jobs.receiveContact(w, r, os.Getenv("SOURCEBOUND_CONTACT_TOPIC"), awspkg.PublishNotification)
}

func (jobs *application) receiveContact(w http.ResponseWriter, r *http.Request, topic string, publish func(context.Context, string, string, string) error) {
	w.Header().Set("Cache-Control", "no-store")
	if topic == "" {
		writeAPIError(w, http.StatusServiceUnavailable, "The contact form is temporarily unavailable.")
		return
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		writeAPIError(w, http.StatusForbidden, "Send your message from the Source Bound contact page.")
		return
	}
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		writeAPIError(w, http.StatusUnsupportedMediaType, "Expected a contact form submission.")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	var message apiv1.ContactRequest
	if err != nil || protojson.Unmarshal(body, &message) != nil {
		writeAPIError(w, http.StatusBadRequest, "The contact form could not be read.")
		return
	}
	if message.Website != "" {
		// Automated submissions often fill the hidden field.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	message.Email = strings.TrimSpace(message.Email)
	address, err := mail.ParseAddress(message.Email)
	if err != nil || address.Address != message.Email || len(message.Email) > 254 || strings.ContainsAny(message.Email, "\r\n") {
		writeAPIError(w, http.StatusBadRequest, "Enter one valid email address.")
		return
	}
	message.Order = strings.TrimSpace(message.Order)
	if message.Order != "" && !validOrderCredential(message.Order) {
		writeAPIError(w, http.StatusBadRequest, "Enter the order reference or leave it blank.")
		return
	}
	message.Message = strings.TrimSpace(message.Message)
	if message.Message == "" || utf8.RuneCountInString(message.Message) > 2000 {
		writeAPIError(w, http.StatusBadRequest, "Enter a message of 1–2,000 characters.")
		return
	}
	ctx := r.Context()
	retry, err := jobs.store.ReserveRateLimit(ctx, "contact-limit", storepkg.RateLimitSource(r.RemoteAddr), time.Now(), 3, 30)
	if err != nil {
		writeJobError(w, err)
		return
	}
	if retry > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(int64((retry+time.Second-1)/time.Second), 10))
		writeAPIError(w, http.StatusTooManyRequests, "Message limit reached. Please try again later.")
		return
	}
	bodyText := fmt.Sprintf("Reply email: %s\nOrder reference: %s\n\n%s", message.Email, message.Order, message.Message)
	if err := publish(ctx, topic, "Source Bound - Contact message", bodyText); err != nil {
		writeAPIError(w, http.StatusBadGateway, "Your message could not be sent. Please try again later.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
