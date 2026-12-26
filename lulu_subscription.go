package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

const luluSubscriptionPath = "/admin/orders/lulu-webhook"

type luluSubscription struct {
	ID     json.RawMessage `json:"id,omitempty"`
	URL    string          `json:"url"`
	Topics []string        `json:"topics"`
	Active bool            `json:"is_active"`
}

func (jobs *repositoryJobs) subscribeLuluHTTP(w http.ResponseWriter, r *http.Request) {
	if !jobs.parseAdminReviewForm(w, r, luluSubscriptionPath) {
		return
	}
	c := jobs.checkout
	if c == nil || c.lulu == nil || !strings.HasPrefix(c.origin, "https://") {
		http.Error(w, "Lulu requires a public HTTPS site with checkout enabled.", http.StatusServiceUnavailable)
		return
	}
	if err := c.lulu.ensureSubscription(r.Context(), c.origin+luluWebhookPath); err != nil {
		log.Printf("Lulu webhook setup: %v", err)
		http.Error(w, "Could not confirm the Lulu webhook. "+err.Error(), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/admin/orders", http.StatusSeeOther)
}

type luluWebhookList struct {
	Next    string             `json:"next"`
	Results []luluSubscription `json:"results"`
}

func (list *luluWebhookList) UnmarshalJSON(data []byte) error {
	// Accept both a bare list and a paginated response. An unrecognized
	// response must never be interpreted as permission to create a duplicate.
	type page luluWebhookList
	var decoded page
	var err error
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
		err = json.Unmarshal(data, &decoded.Results)
	} else {
		err = json.Unmarshal(data, &decoded)
	}
	if err != nil || decoded.Results == nil {
		return errors.New("unrecognized Lulu webhook list")
	}
	*list = luluWebhookList(decoded)
	return nil
}

func (c *luluConfig) findSubscription(ctx context.Context, token, callback string) (*luluSubscription, error) {
	// Construct pagination URLs locally so credentials stay on the Lulu host.
	for page := 1; page <= 100; page++ {
		target := c.apiOrigin() + "/webhooks/"
		if page > 1 {
			target += fmt.Sprintf("?page=%d", page)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		var list luluWebhookList
		if err := c.request(req, http.StatusOK, &list); err != nil {
			return nil, err
		}
		for _, hook := range list.Results {
			if hook.URL == callback {
				return &hook, nil
			}
		}
		if list.Next == "" {
			return nil, nil
		}
	}
	return nil, errors.New("too many Lulu webhook pages")
}

func (hook *luluSubscription) enabled() bool {
	return hook != nil && hook.Active && slices.Contains(hook.Topics, luluStatusTopic)
}

var webhookIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// Share the same callback and topic checks between display and setup.
func (c *luluConfig) subscription(ctx context.Context, callback string) (string, *luluSubscription, error) {
	token, err := c.accessToken(ctx)
	if err != nil {
		return "", nil, webhookSetupError("authentication", err)
	}
	hook, err := c.findSubscription(ctx, token, callback)
	if err != nil {
		return "", nil, webhookSetupError("listing subscriptions", err)
	}
	return token, hook, nil
}

type webhookView struct {
	URL, Status, Tone, Action, Error string
}

func (c *luluConfig) webhookView(ctx context.Context, callback string) webhookView {
	// Keep the orders page usable during a Lulu outage.
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, hook, err := c.subscription(ctx, callback)
	view := webhookView{URL: callback, Tone: "required"}
	switch {
	case err != nil:
		view.Status, view.Error = "Status unavailable", err.Error()
	case hook == nil:
		view.Status, view.Action = "Not registered", "Enable Lulu webhook"
	case !hook.Active:
		view.Status, view.Action = "Disabled", "Reactivate Lulu webhook"
	case !hook.enabled():
		view.Status, view.Action = "Missing print job updates", "Enable print job updates"
	default:
		view.Status, view.Tone = "Active", "approved"
	}
	return view
}

func (c *luluConfig) ensureSubscription(ctx context.Context, callback string) error {
	token, hook, err := c.subscription(ctx, callback)
	if err != nil {
		return err
	}
	if hook.enabled() {
		return nil
	}

	method, target, step := http.MethodPost, c.apiOrigin()+"/webhooks/", "creating the subscription"
	subscription := luluSubscription{URL: callback, Topics: []string{luluStatusTopic}, Active: true}
	if hook != nil {
		id := string(hook.ID)
		if len(id) > 0 && id[0] == '"' {
			if err := json.Unmarshal(hook.ID, &id); err != nil {
				return errors.New("Invalid Lulu webhook ID.")
			}
		}
		if !webhookIDPattern.MatchString(id) || id == "null" || id == "0" {
			return errors.New("Invalid Lulu webhook ID.")
		}
		method, target, step = http.MethodPut, target+id+"/", "updating the subscription"
		subscription.Topics = hook.Topics
		if !slices.Contains(subscription.Topics, luluStatusTopic) {
			subscription.Topics = append(subscription.Topics, luluStatusTopic)
		}
	}
	data, err := json.Marshal(subscription)
	if err != nil {
		return errors.New("Could not encode the webhook settings.")
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(data))
	if err != nil {
		return errors.New("Invalid Lulu API URL.")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return webhookSetupError(step, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return webhookSetupError(step, luluHTTPError(resp.StatusCode))
	}
	var result luluSubscription
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result) == nil && result.URL == callback && result.enabled() {
		return nil
	}
	// A successful write may return an empty body or only a subscription ID.
	// Verify it with a read, never by posting the same registration twice.
	saved, err := c.findSubscription(ctx, token, callback)
	if err != nil {
		return webhookSetupError("checking the saved subscription", err)
	}
	if !saved.enabled() {
		return errors.New("Lulu accepted the request but did not list an active subscription for this URL.")
	}
	return nil
}

func webhookSetupError(step string, err error) error {
	var status luluHTTPError
	switch {
	case errors.As(err, &status):
		return fmt.Errorf("Lulu returned HTTP %d while %s.", int(status), step)
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("Request timed out while %s.", step)
	case errors.Is(err, errInvalidLuluResponse):
		return fmt.Errorf("Unexpected response format while %s.", step)
	default:
		return fmt.Errorf("Request failed while %s.", step)
	}
}
