package api

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/testdb"
	"stadvdb-mco2/internal/web"
)

const conflictsPath = "/fragments/conflicts"

func sampleConflict() db.ConflictRow {
	return db.ConflictRow{
		TripID: 1000000012, Version: 2, SourceNode: "frag2", WinnerNode: "central",
		LocalPayload:    []byte(`{"TaxiType":1,"PULocationID":100,"FareAmount":21.5,"Deleted":1}`),
		IncomingPayload: []byte(`{"TaxiType":2,"PULocationID":7,"FareAmount":33.25}`),
		CreatedAt:       time.Date(2025, 7, 4, 10, 30, 5, 0, time.UTC),
	}
}

func assertFragment(t *testing.T, s *Server, wants ...string) string {
	t.Helper()
	code, body := page(t, s, "GET", conflictsPath)
	if code != http.StatusOK {
		t.Fatalf("got %d %s", code, body)
	}
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("the fragment is missing %q: %s", want, body)
		}
	}
	return body
}

func TestConflictsFragmentOnCentralShowsTheRows(t *testing.T) {
	lister := &fakeLister{conflicts: []db.ConflictRow{sampleConflict()}}
	s := newPagesAPI(t, config.Config{}, lister, nil)
	assertFragment(t, s, "1000000012", "<td>2</td>", "<td>frag2</td>", "<td>central</td>",
		"fare 21.50, taxi 1, location 100, deleted", "fare 33.25, taxi 2, location 7",
		"07-04 18:30:05")
	if lister.gotLimit != conflictLimit {
		t.Errorf("asked for %d rows, want %d", lister.gotLimit, conflictLimit)
	}
}

func TestConflictsFragmentWithNoRowsOrAFailingQuery(t *testing.T) {
	assertFragment(t, newPagesAPI(t, config.Config{}, &fakeLister{}, nil), "no conflicts logged")
	broken := &fakeLister{err: errors.New("secret dsn detail")}
	body := assertFragment(t, newPagesAPI(t, config.Config{}, broken, nil), "could not read")
	if strings.Contains(body, "secret dsn detail") {
		t.Error("the database error must not reach the page")
	}
}

func TestConflictsFragmentOnAFragmentNodePointsToCentral(t *testing.T) {
	for _, role := range []string{config.RoleFrag2, config.RoleFrag3} {
		lister := &fakeLister{conflicts: []db.ConflictRow{sampleConflict()}}
		s := newPagesAPI(t, config.Config{}, lister, nil)
		s.cfg.Role = role
		body := assertFragment(t, s, "lives on Central")
		if lister.callsCount != 0 || strings.Contains(body, "<table") {
			t.Errorf("%s must not read or show a log", role)
		}
	}
}

func TestConflictsFragmentWhileThisNodeIsDown(t *testing.T) {
	lister := &fakeLister{}
	s := newPagesAPI(t, config.Config{}, lister, &fakePeers{})
	send(s.Handler(), "POST", "/admin/down", "")
	assertFragment(t, s, "simulated crash", "unavailable")
	if lister.callsCount != 0 {
		t.Error("a crashed node must not query the database")
	}
}

func TestClusterPageRefreshesTheConflicts(t *testing.T) {
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, &fakePeers{})
	_, body := page(t, s, "GET", "/cluster")
	if !strings.Contains(body, "<h2>Conflicts</h2>") ||
		!strings.Contains(body, `hx-get="/fragments/conflicts" hx-trigger="load, every 2s"`) {
		t.Error("the Cluster page should poll the conflicts fragment")
	}
}

func TestRealConflictLogIsReadNewestFirst(t *testing.T) {
	d := testdb.Open(t, dbTestSchema)
	clean := func() { d.Exec(`DELETE FROM conflict_log`) }
	clean()
	t.Cleanup(clean)
	for index, id := range []int64{dbTripID, missingTrip} {
		_, err := d.Exec(`INSERT INTO conflict_log (trip_id, version, source_node, winner_node,
			local_payload, incoming_payload, created_at) VALUES (?, 2, 'frag2', 'central',
			'{"FareAmount":1}', '{"FareAmount":2}', ?)`, id,
			time.Date(2025, 7, 4, 10, index, 0, 0, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
	}
	tmpl, err := web.Templates()
	if err != nil {
		t.Fatal(err)
	}
	s := New(config.Config{Role: config.RoleCentral}, d, tmpl, nil)
	body := assertFragment(t, s, "fare 1.00", "fare 2.00")
	older, newer := strings.Index(body, "7100000001"), strings.Index(body, "7100000999")
	if newer < 0 || older < newer {
		t.Errorf("want the newest row first, got positions %d and %d", newer, older)
	}
}
