package web

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/egekocabas/munichbrief/internal/contact"
)

type turnstileTransport func(*http.Request) (*http.Response, error)

func (f turnstileTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTurnstileScope(t *testing.T) {
	s, db := newContactServer(t)
	get := func(path string, enabled bool) {
		t.Helper()
		w := contactRequest(s, "GET", path, nil)
		body := w.Body.String()
		if w.Code != 200 || strings.Contains(body, "private-secret") || strings.Contains(body, "challenges.cloudflare.com") {
			t.Fatalf("unexpected response for %s", path)
		}
		for _, marker := range []string{`id="turnstile-consent"`, `data-sitekey="public-site"`, staticAssets["turnstile.js"].path, `<fieldset class="grid gap-5" disabled`, `type="submit" disabled`} {
			if strings.Contains(body, marker) != enabled {
				t.Fatalf("%s marker %s: wanted %v", path, marker, enabled)
			}
		}
		if w.Header().Get("Content-Security-Policy") != contentSecurityPolicy(enabled) {
			t.Fatal("wrong CSP for", path)
		}
		if enabled && (!strings.Contains(body, `mailto:contact@munichbrief.de`) || !strings.Contains(body, `<body hx-boost="false"`)) {
			t.Fatal("missing fallback or full navigation")
		}
	}
	get("/en/contact", false)
	s.options.Turnstile = contact.Turnstile{SiteKey: "public-site", SecretKey: "private-secret"}
	get("/de/contact", true)
	get("/en/privacy", false)
	if !strings.Contains(contactRequest(s, "GET", "/en/privacy", nil).Body.String(), "turnstile-privacy-policy") {
		t.Fatal("missing privacy update")
	}
	if err := db.SetContactControl(context.Background(), "form", false); err != nil {
		t.Fatal(err)
	}
	get("/en/contact", false)
}

func TestContactTurnstileVerification(t *testing.T) {
	const success = `{"success":true,"hostname":"munichbrief.de","action":"contact"}`
	for _, tc := range []struct {
		name, consent, token, result string
		status                       int
	}{
		{"no consent", "", "challenge", "", 403},
		{"no token", "yes", "", "", 403},
		{"oversized", "yes", strings.Repeat("x", 2049), "", 403},
		{"expired", "yes", "challenge", `{"success":false,"error-codes":["timeout-or-duplicate"]}`, 403},
		{"wrong hostname", "yes", "challenge", strings.Replace(success, "munichbrief.de", "example.org", 1), 403},
		{"wrong action", "yes", "challenge", strings.Replace(success, "contact", "login", 1), 403},
		{"bad JSON", "yes", "challenge", "{", 503},
		{"timeout", "yes", "challenge", "timeout", 503},
		{"provider outage", "yes", "challenge", "unavailable", 503},
		{"success", "yes", "challenge", success, 303},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, db := newContactServer(t)
			called := false
			s.options.Turnstile = contact.Turnstile{SiteKey: "site", SecretKey: "private-secret", Transport: turnstileTransport(func(r *http.Request) (*http.Response, error) {
				called = true
				if _, ok := r.Context().Deadline(); !ok || r.Method != "POST" || r.URL.String() != "https://challenges.cloudflare.com/turnstile/v0/siteverify" {
					t.Fatal("unexpected Siteverify request")
				}
				if err := r.ParseForm(); err != nil || len(r.PostForm) != 2 || r.PostForm.Get("secret") != "private-secret" || r.PostForm.Get("response") != "challenge" {
					t.Fatal("unexpected Siteverify payload")
				}
				if tc.result == "timeout" {
					return nil, context.DeadlineExceeded
				}
				status := 200
				if tc.result == "unavailable" {
					status = 503
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(tc.result))}, nil
			})}
			cookie, token := findContactForm(t, contactRequest(s, "GET", "/en/contact", nil))
			form := url.Values{"token": {token}, "email": {"reader@example.org"}, "topic": {"general"}, "message": {"My draft"}, "turnstile-consent": {tc.consent}, "cf-turnstile-response": {tc.token}}
			w := contactRequest(s, "POST", "/en/contact", form, cookie)
			if w.Code != tc.status || called != (tc.result != "") {
				t.Fatalf("HTTP %d, provider called %v", w.Code, called)
			}
			_, count, err := db.ListContacts(context.Background(), "", 1)
			if err != nil || (count == 1) != (tc.status == 303) {
				t.Fatalf("stored %d messages: %v", count, err)
			}
			if tc.status != 303 && (!strings.Contains(w.Body.String(), "My draft") || strings.Contains(w.Body.String(), "private-secret")) {
				t.Fatal("draft lost or secret exposed")
			}
		})
	}
}
