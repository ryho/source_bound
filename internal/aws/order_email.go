package aws

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
)

// SendOrderEmail uses SES simple messages without click tracking. The order
// link contains a private token, so never log a message or its response body.
func SendOrderEmail(ctx context.Context, from, to, subject, plain, html string) error {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil || cfg.Region == "" {
		return errors.New("SES configuration unavailable")
	}
	creds, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return errors.New("SES credentials unavailable")
	}
	content := func(data string) map[string]string {
		return map[string]string{"Data": data, "Charset": "UTF-8"}
	}
	payload, err := json.Marshal(map[string]any{
		"FromEmailAddress": "Source Bound <" + from + ">",
		"Destination":      map[string]any{"ToAddresses": []string{to}},
		"Content": map[string]any{"Simple": map[string]any{
			"Subject": content(subject),
			"Body":    map[string]any{"Text": content(plain), "Html": content(html)},
		}},
	})
	if err != nil {
		return errors.New("could not encode order email")
	}
	endpoint := "https://email." + cfg.Region + ".amazonaws.com/v2/email/outbound-emails"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return errors.New("could not prepare SES request")
	}
	req.Header.Set("Content-Type", "application/json")
	hash := sha256.Sum256(payload)
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, hex.EncodeToString(hash[:]), "ses", cfg.Region, time.Now()); err != nil {
		return errors.New("could not sign SES request")
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("SES request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("SES returned HTTP %d", resp.StatusCode)
	}
	return nil
}
