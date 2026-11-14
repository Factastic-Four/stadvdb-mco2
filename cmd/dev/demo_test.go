package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stadvdb-mco2/internal/status"
)

func healthy(name string, rows int64) nodeReport {
	return nodeReport{
		name: name, url: "http://" + name,
		status: status.Status{Role: name, Up: true, DBOK: true, RowCount: rows},
	}
}

func goodReports() []nodeReport {
	return []nodeReport{healthy("central", 100), healthy("frag2", 60), healthy("frag3", 40)}
}

func joined(lines []string) string { return strings.Join(lines, "\n") }

func TestEvaluateDemoAllGood(t *testing.T) {
	lines, ok := evaluateDemo(goodReports())
	if !ok || strings.Contains(joined(lines), "FAILED") {
		t.Fatalf("expected ready, got %v", lines)
	}
	if !strings.Contains(joined(lines), "frag2 60 + frag3 40 = central 100") {
		t.Errorf("the row check is missing: %v", lines)
	}
	if !strings.Contains(joined(lines), "no default isolation") {
		t.Errorf("the isolation hint is missing: %v", lines)
	}
}

func TestEvaluateDemoShowsADefaultIsolation(t *testing.T) {
	reports := goodReports()
	reports[0].status.DefaultIsolation = "REPEATABLE READ"
	lines, ok := evaluateDemo(reports)
	if !ok || !strings.Contains(joined(lines), "default isolation: REPEATABLE READ") {
		t.Errorf("got %v", lines)
	}
}

func TestEvaluateDemoFailures(t *testing.T) {
	cases := map[string]func([]nodeReport){
		"unreachable":   func(r []nodeReport) { r[1].err = http.ErrServerClosed },
		"DOWN":          func(r []nodeReport) { r[2].status.Up = false },
		"database":      func(r []nodeReport) { r[0].status.DBOK = false },
		"pending":       func(r []nodeReport) { r[1].status.PendingOutbox = 3 },
		"rows: central": func(r []nodeReport) { r[0].status.RowCount = 99 },
	}
	for want, mutate := range cases {
		reports := goodReports()
		mutate(reports)
		lines, ok := evaluateDemo(reports)
		if ok || !strings.Contains(joined(lines), "FAILED") ||
			!strings.Contains(joined(lines), strings.TrimPrefix(want, "rows: ")) {
			t.Errorf("%s: got ok=%v %v", want, ok, lines)
		}
	}
}

func TestEvaluateDemoReportsEveryBrokenNode(t *testing.T) {
	reports := goodReports()
	reports[1].status.Up = false
	reports[2].err = http.ErrServerClosed
	lines, _ := evaluateDemo(reports)
	if strings.Count(joined(lines), "FAILED") != 2 {
		t.Errorf("both broken nodes should be listed: %v", lines)
	}
}

func TestFetchStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/status" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"role":"frag2","up":true,"db_ok":true,"row_count":7,` +
			`"default_isolation":"RC"}`))
	}))
	defer server.Close()
	got, err := fetchStatus(server.URL)
	if err != nil || got.Role != "frag2" || got.RowCount != 7 || got.DefaultIsolation != "RC" {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestFetchStatusErrors(t *testing.T) {
	if _, err := fetchStatus(""); err == nil {
		t.Error("an empty URL should fail")
	}
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer broken.Close()
	if _, err := fetchStatus(broken.URL); err == nil {
		t.Error("a 500 should fail")
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	url := closed.URL
	closed.Close()
	if _, err := fetchStatus(url); err == nil {
		t.Error("a refused connection should fail")
	}
}

func TestCollectReportsUsesTheConfiguredURLs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"up":true,"db_ok":true,"row_count":1}`))
	}))
	defer server.Close()
	settings := []string{
		"CENTRAL_URL=" + server.URL, "FRAG2_URL=" + server.URL, "FRAG3_URL=",
	}
	reports := collectReports(settings)
	if len(reports) != 3 || reports[0].err != nil || reports[1].err != nil || reports[2].err == nil {
		t.Errorf("got %+v", reports)
	}
}
