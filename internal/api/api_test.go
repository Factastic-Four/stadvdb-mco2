package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/web"
)

func TestSimulatedCrash(t *testing.T) {
	tmpl, err := web.Templates()
	if err != nil {
		t.Fatal(err)
	}
	// nil DB is fine: while down, no handler reachable in this test touches it.
	server := New(config.Config{Role: "central", NodeID: "central"}, nil, tmpl, nil)
	stopRecoveryAtCleanup(t, server)
	h := server.Handler()

	do := func(method, path string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))

		return rec.Code
	}

	if code := do("POST", "/admin/down"); code != http.StatusOK {
		t.Fatalf("admin/down: %d", code)
	}
	if code := do("POST", "/api/trips/1/read"); code != http.StatusServiceUnavailable {
		t.Errorf("read while down: %d, want 503", code)
	}
	if code := do("POST", "/internal/replicate"); code != http.StatusServiceUnavailable {
		t.Errorf("replicate while down: %d, want 503", code)
	}
	if code := do("GET", "/api/status"); code != http.StatusOK {
		t.Errorf("status while down: %d, want 200", code)
	}
	if code := do("GET", "/"); code != http.StatusOK {
		t.Errorf("index while down: %d, want 200", code)
	}
	do("POST", "/admin/up")
	if code := do("POST", "/api/trips/1/delete?isolation=RC"); code == http.StatusNotImplemented {
		t.Errorf("delete while up: %d, want 501", code)
	}
}

// stopRecoveryAtCleanup cancels the recovery that /admin/up starts and waits for it, so
// it cannot keep running, or keep logging, into a later test.
func stopRecoveryAtCleanup(t *testing.T, server *Server) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	server.WithContext(ctx)
	t.Cleanup(func() {
		cancel()
		server.recoveries.Wait()
	})
}

func newTestHandler(t *testing.T, events *eventlog.Log) http.Handler {
	t.Helper()
	tmpl, err := web.Templates()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Role: "central", NodeID: "central"}
	server := New(cfg, nil, tmpl, events)
	stopRecoveryAtCleanup(t, server)
	return server.Handler()
}

func getBody(h http.Handler, method, path string) string {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec.Body.String()
}

func TestLogFragmentShowsEventsNewestFirst(t *testing.T) {
	events, err := eventlog.NewLog("central", 10)
	if err != nil {
		t.Fatal(err)
	}

	events.Add(eventlog.KindTxn, "first <b>event</b>")
	events.Add(eventlog.KindError, "second event")
	body := getBody(newTestHandler(t, events), "GET", "/fragments/log")

	if strings.Index(body, "second event") > strings.Index(body, "first") {
		t.Error("newest event should come first")
	}
	if !strings.Contains(body, "TXN") || !strings.Contains(body, "ERROR") {
		t.Error("kinds are missing from the table")
	}
	if strings.Contains(body, "<b>event</b>") {
		t.Error("message must be HTML-escaped")
	}
}

func TestLogFragmentWithNoEventsOrNoLog(t *testing.T) {
	empty, err := eventlog.NewLog("central", 10)
	if err != nil {
		t.Fatal(err)
	}

	for _, events := range []*eventlog.Log{empty, nil} {
		body := getBody(newTestHandler(t, events), "GET", "/fragments/log")
		if !strings.Contains(body, "no events yet") {
			t.Errorf("expected the empty row, got %q", body)
		}
	}
}

func TestAdminDownAndUpAreLogged(t *testing.T) {
	events, err := eventlog.NewLog("central", 10)
	if err != nil {
		t.Fatal(err)
	}
	h := newTestHandler(t, events)
	getBody(h, "POST", "/admin/down")
	getBody(h, "POST", "/admin/up")
	// /admin/up also starts a recovery, which logs RECOVERY events into the same log.
	var recent []eventlog.Event
	for _, event := range events.Recent(10) {
		if event.Kind == eventlog.KindNode {
			recent = append(recent, event)
		}
	}
	if len(recent) != 2 {
		t.Fatalf("expected two NODE events, got %+v", recent)
	}
	if !strings.Contains(recent[1].Message, "DOWN") || !strings.Contains(recent[0].Message, "UP") {
		t.Errorf("unexpected messages %+v", recent)
	}
}

func TestDownMessage(t *testing.T) {
	if downMessage(true) == downMessage(false) {
		t.Error("down and up messages must differ")
	}
}

func TestStylesheetIsServed(t *testing.T) {
	h := newTestHandler(t, nil)
	getBody(h, "POST", "/admin/down")
	body := getBody(h, "GET", "/static/style.css")
	if !strings.Contains(body, "--accent") {
		t.Error("style.css was not served")
	}

	page := getBody(h, "GET", "/")
	if !strings.Contains(page, `href="/static/style.css"`) || strings.Contains(page, "<style>") {
		t.Error("the page should link the stylesheet and have no inline style block")
	}
}
