package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/web"
)

const testSecret = "s3cret-value-123"

func newSecretAPI(t *testing.T, secret string) (http.Handler, *eventlog.Log) {
	t.Helper()
	tmpl, err := web.Templates()
	if err != nil {
		t.Fatal(err)
	}
	events, err := eventlog.NewLog("central", 20)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Role: "central", NodeID: "central", ClusterSecret: secret}
	server := New(cfg, nil, tmpl, events)
	stopRecoveryAtCleanup(t, server)
	return server.Handler(), events
}

func sendWithSecret(h http.Handler, method, path, secret string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, nil)
	if secret != "" {
		request.Header.Set(config.ClusterSecretHeader, secret)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, request)
	return rec
}

func TestNeedsSecret(t *testing.T) {
	protected := []string{"/admin/down", "/admin/up", "/internal/replicate", "/internal/x/y"}
	for _, path := range protected {
		if !needsSecret(path) {
			t.Errorf("%s should need the secret", path)
		}
	}
	open := []string{"/", "/healthz", "/api/status", "/api/trips/1/read", "/static/x", "/admin"}
	for _, path := range open {
		if needsSecret(path) {
			t.Errorf("%s should stay open", path)
		}
	}
}

func TestSecretMatches(t *testing.T) {
	if !secretMatches("abc", "abc") || secretMatches("abc", "abd") || secretMatches("abc", "") {
		t.Error("secretMatches gave a wrong answer")
	}
}

func TestMiddlewareAcceptsTheRightSecret(t *testing.T) {
	h, _ := newSecretAPI(t, testSecret)
	for _, path := range []string{"/admin/down", "/admin/up"} {
		if rec := sendWithSecret(h, "POST", path, testSecret); rec.Code != http.StatusOK {
			t.Errorf("%s with the right secret: %d", path, rec.Code)
		}
	}
	rec := sendWithSecret(h, "POST", "/internal/replicate", testSecret)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("replicate with the right secret should reach the receiver and get 400: %d", rec.Code)
	}
}

func TestMiddlewareRejectsWrongOrMissingSecret(t *testing.T) {
	h, events := newSecretAPI(t, testSecret)
	cases := map[string]string{"missing": "", "wrong": "nope-nope", "prefix": testSecret[:5]}
	for name, given := range cases {
		for _, path := range []string{"/admin/down", "/internal/replicate"} {
			rec := sendWithSecret(h, "POST", path, given)
			body := decode(t, rec)
			if rec.Code != http.StatusUnauthorized || body["error"] == nil {
				t.Errorf("%s secret on %s: got %d %s", name, path, rec.Code, rec.Body.String())
			}
		}
	}
	if len(events.Recent(50)) != 6 {
		t.Errorf("expected 6 ERROR events, got %d", len(events.Recent(50)))
	}
}

func TestRejectionDoesNotChangeTheNodeState(t *testing.T) {
	h, _ := newSecretAPI(t, testSecret)
	sendWithSecret(h, "POST", "/admin/down", "wrong")
	if rec := sendWithSecret(h, "POST", "/api/trips/1/read?isolation=RC", ""); rec.Code == 503 {
		t.Error("a rejected /admin/down must not crash the node")
	}
}

func TestOpenRoutesNeedNoSecret(t *testing.T) {
	h, _ := newSecretAPI(t, testSecret)
	sendWithSecret(h, "POST", "/admin/down", testSecret)
	for _, path := range []string{"/healthz", "/api/status", "/"} {
		if rec := sendWithSecret(h, "GET", path, ""); rec.Code != http.StatusOK {
			t.Errorf("%s without a secret: %d", path, rec.Code)
		}
	}
}

func TestNoSecretConfiguredSkipsTheCheck(t *testing.T) {
	h, events := newSecretAPI(t, "")
	for _, path := range []string{"/admin/down", "/admin/up"} {
		if rec := sendWithSecret(h, "POST", path, ""); rec.Code != http.StatusOK {
			t.Errorf("%s with no secret configured: %d", path, rec.Code)
		}
	}
	if rec := sendWithSecret(h, "POST", "/internal/replicate", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("replicate with no secret configured: %d", rec.Code)
	}
	for _, event := range events.Recent(50) {
		if event.Kind == eventlog.KindError {
			t.Errorf("unexpected ERROR event %q", event.Message)
		}
	}
}

func TestSecretNeverAppearsInEventsOrResponses(t *testing.T) {
	h, events := newSecretAPI(t, testSecret)
	attempt := "attempt-" + testSecret[:6]
	rec := sendWithSecret(h, "POST", "/admin/down", attempt)
	leaks := func(text string) bool {
		return strings.Contains(text, testSecret) || strings.Contains(text, attempt)
	}
	if leaks(rec.Body.String()) {
		t.Errorf("the 401 body leaks a secret: %s", rec.Body.String())
	}
	for _, event := range events.Recent(50) {
		if leaks(event.Message) {
			t.Errorf("an event leaks a secret: %q", event.Message)
		}
	}
}

func TestPageSendsTheSecretToHtmxOnlyWhenSet(t *testing.T) {
	h, _ := newSecretAPI(t, testSecret)
	sendWithSecret(h, "POST", "/admin/down", testSecret)
	page := sendWithSecret(h, "GET", "/", "").Body.String()
	hasAll := strings.Contains(page, "hx-headers=") && strings.Contains(page, testSecret)
	if !hasAll || !strings.Contains(page, config.ClusterSecretHeader) {
		t.Error("the page should carry the secret in hx-headers when one is set")
	}
	plain, _ := newSecretAPI(t, "")
	sendWithSecret(plain, "POST", "/admin/down", "")
	body := sendWithSecret(plain, "GET", "/", "").Body.String()
	if strings.Contains(body, "hx-headers") {
		t.Error("the page must not have hx-headers when no secret is set")
	}
}

func TestHeadersJSON(t *testing.T) {
	withSecret := &Server{cfg: config.Config{ClusterSecret: `a"b`}}
	if got := withSecret.headersJSON(); got != `{"X-Cluster-Secret":"a\"b"}` {
		t.Errorf("got %s", got)
	}
	if got := (&Server{}).headersJSON(); got != "" {
		t.Errorf("no secret should give an empty string, got %q", got)
	}
}
