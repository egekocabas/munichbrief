package contact

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Turnstile is optional. Only SiteKey belongs in the rendered form.
type Turnstile struct {
	SiteKey, SecretKey string
	Transport          http.RoundTripper
}

func (t Turnstile) Verify(ctx context.Context, token, hostname string) (bool, error) {
	if token == "" || len(token) > 2048 || t.SecretKey == "" || hostname == "" {
		return false, nil
	}
	// No visitor IP, form fields or session identifiers are sent to Siteverify.
	body := url.Values{"secret": {t.SecretKey}, "response": {token}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://challenges.cloudflare.com/turnstile/v0/siteverify", strings.NewReader(body.Encode()))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := http.Client{Timeout: 5 * time.Second, Transport: t.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false, errors.New("Turnstile verification unavailable")
	}
	var result struct {
		Success  bool   `json:"success"`
		Hostname string `json:"hostname"`
		Action   string `json:"action"`
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 16385))
	if err != nil || len(data) > 16384 || json.Unmarshal(data, &result) != nil {
		return false, errors.New("invalid Turnstile verification response")
	}
	return result.Success && strings.EqualFold(result.Hostname, hostname) && result.Action == "contact", nil
}
