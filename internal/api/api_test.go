package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/web"
)

func TestSimulatedCrash(t *testing.T) {
	tmpl, err := web.Templates()
	if err != nil {
		t.Fatal(err)
	}
	// nil DB is fine: while down, no handler reachable in this test touches it.
	h := New(config.Config{Role: "central", NodeID: "central"}, nil, tmpl).Handler()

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
	if code := do("POST", "/api/trips/1/read"); code != http.StatusNotImplemented {
		t.Errorf("read while up: %d, want 501", code)
	}
}
