package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/status"
	"stadvdb-mco2/internal/web"
)

type fakeLister struct {
	rows       []db.TripRow
	err        error
	getRow     db.TripRow
	getErr     error
	gotLimit   int
	gotOffset  int
	gotSearch  string
	callsCount int
	conflicts  []db.ConflictRow
}

func (f *fakeLister) GetTrip(_ context.Context, tripID int64) (db.TripRow, error) {
	f.callsCount++
	row := f.getRow
	row.TripID = tripID
	return row, f.getErr
}

func (f *fakeLister) ListConflicts(_ context.Context, limit int) ([]db.ConflictRow, error) {
	f.callsCount++
	f.gotLimit = limit
	return f.conflicts, f.err
}

func (f *fakeLister) ListTrips(
	_ context.Context, limit, offset int, search string,
) ([]db.TripRow, error) {
	f.callsCount++
	f.gotLimit, f.gotOffset, f.gotSearch = limit, offset, search
	return f.rows, f.err
}

type fakePeers struct {
	results     map[string]status.Status
	errs        map[string]error
	events      map[string][]eventlog.Event
	eventErrs   map[string]error
	setDownErr  error
	setDownRole string
	setDownFlag bool
	setDownRuns int
}

func (f *fakePeers) Status(_ context.Context, role string) (status.Status, error) {
	return f.results[role], f.errs[role]
}

func (f *fakePeers) SetDown(_ context.Context, role string, down bool) error {
	f.setDownRuns++
	f.setDownRole, f.setDownFlag = role, down
	return f.setDownErr
}

func (f *fakePeers) Events(_ context.Context, role string, _ int) ([]eventlog.Event, error) {
	return f.events[role], f.eventErrs[role]
}

func rowsFrom(first, count int) []db.TripRow {
	moment := time.Date(2025, 7, 4, 8, 30, 0, 0, time.UTC)
	rows := make([]db.TripRow, 0, count)
	for index := 0; index < count; index++ {
		rows = append(rows, db.TripRow{
			TripID: int64(first + index), TaxiType: 2, PickupDatetime: moment,
			PULocationID: 161, FareAmount: 12.5, PickupMonth: 7, Version: 4, UpdatedAt: moment,
		})
	}
	return rows
}

func newPagesAPI(
	t *testing.T, cfg config.Config, lister Lister, peers Peers,
) *Server {
	t.Helper()
	tmpl, err := web.Templates()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Role, cfg.NodeID = "central", "central"
	return New(cfg, nil, tmpl, nil).WithLister(lister).WithPeers(peers)
}

func page(t *testing.T, s *Server, method, path string) (int, string) {
	t.Helper()
	rec := send(s.Handler(), method, path, "")
	return rec.Code, rec.Body.String()
}

func TestTripsFragmentShowsRowsAndTheVersionColumn(t *testing.T) {
	lister := &fakeLister{rows: rowsFrom(100, 3)}
	code, body := page(t, newPagesAPI(t, config.Config{}, lister, nil), "GET", "/fragments/trips")
	if code != http.StatusOK {
		t.Fatalf("got %d", code)
	}
	for _, want := range []string{"version", "100", "102", "2 green", "12.50", "2025-07-04 08:30:00"} {
		if !strings.Contains(body, want) {
			t.Errorf("the table is missing %q", want)
		}
	}
	if lister.gotLimit != tripsPageSize+1 || lister.gotOffset != 0 || lister.gotSearch != "" {
		t.Errorf("lister got %d %d %q", lister.gotLimit, lister.gotOffset, lister.gotSearch)
	}
	if strings.Contains(body, ">Next<") || strings.Contains(body, ">Previous<") {
		t.Error("a single short page needs no pager buttons")
	}
}

func TestTripsFragmentPagesWithNextAndPrevious(t *testing.T) {
	lister := &fakeLister{rows: rowsFrom(1, tripsPageSize+1)}
	s := newPagesAPI(t, config.Config{}, lister, nil)
	offset := tripsPageSize
	_, body := page(t, s, "GET", fmt.Sprintf("/fragments/trips?offset=%d&search=", offset))
	if !strings.Contains(body, ">Next<") || !strings.Contains(body, ">Previous<") {
		t.Error("a middle page needs both buttons")
	}
	next, previous := fmt.Sprintf("offset=%d", 2*offset), "offset=0"
	if !strings.Contains(body, next) || !strings.Contains(body, previous) {
		t.Error("the buttons should point at the next and previous offsets")
	}
	if strings.Contains(body, fmt.Sprintf("<td>%d</td>", tripsPageSize+1)) {
		t.Error("the extra row used to detect a next page must not be shown")
	}
	if lister.gotOffset != offset {
		t.Errorf("offset %d was not passed on", lister.gotOffset)
	}
}

func TestTripsFragmentPassesTheSearchAndKeepsItInTheLinks(t *testing.T) {
	lister := &fakeLister{rows: rowsFrom(42, 1)}
	s := newPagesAPI(t, config.Config{}, lister, nil)
	_, body := page(t, s, "GET", "/fragments/trips?search=42")
	if lister.gotSearch != "42" || !strings.Contains(body, "search=42") {
		t.Errorf("search %q, body %s", lister.gotSearch, body)
	}
}

func TestTripsFragmentEmptyTable(t *testing.T) {
	code, body := page(t, newPagesAPI(t, config.Config{}, &fakeLister{}, nil),
		"GET", "/fragments/trips")
	if code != http.StatusOK || !strings.Contains(body, "no trips") {
		t.Errorf("got %d %s", code, body)
	}
}

func TestTripsFragmentFailingQueryShowsAnEmptyTableNotACrash(t *testing.T) {
	lister := &fakeLister{err: errors.New("connection lost")}
	code, body := page(t, newPagesAPI(t, config.Config{}, lister, nil), "GET", "/fragments/trips")
	if code != http.StatusOK || !strings.Contains(body, "could not read trips") ||
		!strings.Contains(body, "no trips") {
		t.Errorf("got %d %s", code, body)
	}
	if strings.Contains(body, "connection lost") {
		t.Error("internal error text should not reach the page")
	}
}

func TestTripsFragmentBadInputGivesAnEmptyTable(t *testing.T) {
	bad := db.ErrBadListArgs
	lister := &fakeLister{err: bad}
	s := newPagesAPI(t, config.Config{}, lister, nil)
	code, body := page(t, s, "GET", "/fragments/trips?search=abc")
	if code != http.StatusOK || !strings.Contains(body, "no trips") {
		t.Errorf("bad search: got %d %s", code, body)
	}
	for _, path := range []string{"/fragments/trips?offset=-5", "/fragments/trips?offset=abc"} {
		lister.callsCount = 0
		code, body = page(t, s, "GET", path)
		if code != http.StatusOK || !strings.Contains(body, "no trips") || lister.callsCount != 0 {
			t.Errorf("%s: got %d, calls %d", path, code, lister.callsCount)
		}
	}
}

func TestTripsFragmentWhileDownShowsUnavailableAndSkipsTheDatabase(t *testing.T) {
	lister := &fakeLister{rows: rowsFrom(1, 3)}
	s := newPagesAPI(t, config.Config{}, lister, nil)
	send(s.Handler(), "POST", "/admin/down", "")
	code, body := page(t, s, "GET", "/fragments/trips")
	if code != http.StatusOK || !strings.Contains(body, "unavailable") || lister.callsCount != 0 {
		t.Errorf("got %d, calls %d, %s", code, lister.callsCount, body)
	}
}

func TestStatusPanelShowsUnavailableWhileDown(t *testing.T) {
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, nil)
	send(s.Handler(), "POST", "/admin/down", "")
	code, body := page(t, s, "GET", "/fragments/status")
	if code != http.StatusOK || strings.Count(body, "unavailable") != 2 {
		t.Errorf("rows and outbox should both say unavailable: %d %s", code, body)
	}
	if strings.Contains(body, "<dd>0</dd>") {
		t.Error("a crashed node must not show 0")
	}
}

func TestClusterFragmentShowsEachNodeAndAnUnreachableOne(t *testing.T) {
	peers := &fakePeers{
		results: map[string]status.Status{
			"central": {Role: "central", Up: true, DBOK: true, RowCount: 300, PendingOutbox: 2},
			"frag2":   {Role: "frag2", Up: false},
		},
		errs: map[string]error{"frag3": errors.New("dial tcp: connection refused")},
	}
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, peers)
	code, body := page(t, s, "GET", "/fragments/cluster")
	if code != http.StatusOK {
		t.Fatalf("got %d", code)
	}
	for _, want := range []string{"central", "frag2", "frag3", "UP", "300", "DOWN", "unreachable"} {
		if !strings.Contains(body, want) {
			t.Errorf("the cluster view is missing %q", want)
		}
	}
	if strings.Count(body, "unavailable") != 2 {
		t.Errorf("the DOWN node should show unavailable twice: %s", body)
	}
}

func TestClusterFragmentSurvivesEveryPeerBeingUnreachable(t *testing.T) {
	broken := errors.New("timeout")
	peers := &fakePeers{errs: map[string]error{"central": broken, "frag2": broken, "frag3": broken}}
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, peers)
	code, body := page(t, s, "GET", "/fragments/cluster")
	if code != http.StatusOK || strings.Count(body, "unreachable") != 3 {
		t.Errorf("got %d %s", code, body)
	}
}

func TestClusterPageAndFragmentWhileThisNodeIsDown(t *testing.T) {
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, &fakePeers{})
	send(s.Handler(), "POST", "/admin/down", "")
	if code, body := page(t, s, "GET", "/cluster"); code != 200 || !strings.Contains(body, "Cluster") {
		t.Errorf("cluster page while down: %d", code)
	}
	code, body := page(t, s, "GET", "/fragments/cluster")
	if code != http.StatusOK || !strings.Contains(body, "simulated crash") {
		t.Errorf("got %d %s", code, body)
	}
}

func TestIndexHasTheToolsTheLogAndTheClusterLink(t *testing.T) {
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, nil)
	send(s.Handler(), "POST", "/admin/down", "")
	code, body := page(t, s, "GET", "/")
	if code != http.StatusOK {
		t.Fatalf("got %d", code)
	}
	wants := []string{
		`href="/cluster"`, "/fragments/log", "Look up", "Delete", "Update", "Insert",
		"fare_amount", "pu_location_id", "taxi_type", "pickup_datetime", "Run case", "hold_ms",
		"/api/trips/{id}/read", "/api/trips/{id}/update", "/api/trips/{id}/delete",
		`hx-post="/api/trips"`, "/admin/run-case/C1-RU", "/admin/run-case/F4",
	}
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("the page is missing %q", want)
		}
	}
	if strings.Contains(body, "trip_id\" min=\"1\" required></label>\n    <label>taxi") {
		t.Error("the insert form must not ask for a trip_id")
	}
}

func TestInsertFormHasNoTripIDField(t *testing.T) {
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, nil)
	send(s.Handler(), "POST", "/admin/down", "")
	_, body := page(t, s, "GET", "/")
	start := strings.Index(body, "<h3>Insert</h3>")
	end := strings.Index(body[start:], "</form>")
	if strings.Contains(body[start:start+end], "trip_id") {
		t.Error("the insert form must leave trip_id out")
	}
}

func TestIsolationSelectorPlaceholderWhenNoDefault(t *testing.T) {
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, nil)
	send(s.Handler(), "POST", "/admin/down", "")
	_, body := page(t, s, "GET", "/")
	if !strings.Contains(body, "choose a level") || strings.Contains(body, " selected>READ") {
		t.Error("with no default there should be a placeholder and no preselected level")
	}
	if strings.Count(body, `name="isolation" required`) != 1 {
		t.Error("there should be one shared, required isolation selector")
	}
}

func TestIsolationSelectorPreselectsTheDefault(t *testing.T) {
	s := newPagesAPI(t, config.Config{DefaultIsolation: "rr"}, &fakeLister{}, nil)
	send(s.Handler(), "POST", "/admin/down", "")
	_, body := page(t, s, "GET", "/")
	if strings.Contains(body, "choose a level") {
		t.Error("the placeholder should be gone when a default is set")
	}
	if strings.Count(body, `<option value="REPEATABLE READ" selected>`) != 1 {
		t.Error("REPEATABLE READ should be preselected in the shared selector")
	}
}

func TestCaseIDsMatchTheTestPlan(t *testing.T) {
	plan, err := os.ReadFile("../../docs/TEST-PLAN.md")
	if err != nil {
		t.Fatal(err)
	}
	ids := caseIDs()
	if len(ids) != 37 {
		t.Fatalf("got %d case ids, want 37", len(ids))
	}
	for _, id := range ids {
		if !strings.Contains(string(plan), "| "+id+" |") {
			t.Errorf("%s is not in docs/TEST-PLAN.md", id)
		}
	}
}

func TestRunCaseNeedsTheClusterSecret(t *testing.T) {
	host := &fakeCaseHost{}
	s := newPagesAPI(t, config.Config{ClusterSecret: testSecret}, &fakeLister{}, nil).WithCases(host)
	if rec := send(s.Handler(), "POST", "/admin/run-case/C1-RU", ""); rec.Code != 401 {
		t.Errorf("without the secret: %d, want 401", rec.Code)
	}
	if rec := sendWithSecret(s.Handler(), "POST", "/admin/run-case/C1-RU", "wrong"); rec.Code != 401 {
		t.Errorf("with a wrong secret: %d, want 401", rec.Code)
	}
	if len(host.started) != 0 {
		t.Fatalf("started %v without the right secret", host.started)
	}
	rec := sendWithSecret(s.Handler(), "POST", "/admin/run-case/C1-RU", testSecret)
	if rec.Code != http.StatusAccepted {
		t.Errorf("with the secret: %d, want 202", rec.Code)
	}
	sendWithSecret(s.Handler(), "POST", "/admin/down", testSecret)
	_, body := page(t, s, "GET", "/")
	if !strings.Contains(body, "hx-headers") {
		t.Error("the page must send the secret with the case buttons")
	}
}

func TestCaseGroupsListEveryCaseInNineRows(t *testing.T) {
	groups := caseGroups()
	if len(groups) != 9 || groups[7].IDs[0] != "V1-RU" || groups[8].IDs[3] != "V1L-SER" ||
		groups[7].Note != slowNote || groups[8].Note != slowNote || len(groups[0].IDs) != 4 || groups[3].IDs[3] != "F4" ||
		groups[4].IDs[4] != "F9" || groups[5].IDs[0] != "A1-RC" || groups[6].IDs[3] != "C2R-SER" {
		t.Errorf("unexpected groups %+v", groups)
	}
	if !isCaseID("C3-SER") || !isCaseID("F7") || !isCaseID("A2-RR") || isCaseID("C4-RU") {
		t.Error("isCaseID gave a wrong answer")
	}
}

func TestChangedRowsAreHighlighted(t *testing.T) {
	rows := rowsFrom(1, 2)
	rows[1].Version = 1
	lister := &fakeLister{rows: rows}
	_, body := page(t, newPagesAPI(t, config.Config{}, lister, nil), "GET", "/fragments/trips")
	if strings.Count(body, `class="changed"`) != 1 {
		t.Error("only rows with a version above 1 should be highlighted")
	}
}

func TestTripsURLEncodesTheSearch(t *testing.T) {
	if got := tripsURL("", 0); got != "/fragments/trips?offset=0" {
		t.Errorf("got %s", got)
	}
	if got := tripsURL("1&x=2", 25); !strings.Contains(got, "search=1%26x%3D2") {
		t.Errorf("got %s", got)
	}
}

func TestToRowViewAndTaxiLabel(t *testing.T) {
	view := toRowView(rowsFrom(5, 1)[0])
	if view.UpdatedAt != "07-04 08:30:00" {
		t.Errorf("updated_at %q is not in the short format", view.UpdatedAt)
	}
	if view.TripID != 5 || view.Fare != "12.50" || view.TaxiType != "2 green" {
		t.Errorf("got %+v", view)
	}
	if taxiLabel(1) != "1 yellow" || taxiLabel(9) != "9" {
		t.Error("unexpected taxi labels")
	}
}
