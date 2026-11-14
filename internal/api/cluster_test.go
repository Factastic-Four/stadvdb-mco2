package api

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/status"
)

func upStatus(role string) status.Status {
	return status.Status{Role: role, Up: true, DBOK: true, RowCount: 10}
}

func threeNodes() *fakePeers {
	return &fakePeers{results: map[string]status.Status{
		"central": upStatus("central"),
		"frag2":   {Role: "frag2", Up: false},
		"frag3":   upStatus("frag3"),
	}}
}

func eventAt(offset int, node, message string) eventlog.Event {
	base := time.Date(2025, 7, 4, 10, 0, 0, 0, time.UTC)
	return eventlog.Event{
		Time: base.Add(time.Duration(offset) * time.Second), Node: node,
		Kind: eventlog.KindRepl, Message: message,
	}
}

func TestClusterCardsOfferCrashOrRecover(t *testing.T) {
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, threeNodes())
	_, body := page(t, s, "GET", "/fragments/cluster")
	for _, want := range []string{
		`hx-post="/admin/cluster/central/down"`, "Crash central",
		`hx-post="/admin/cluster/frag2/up"`, "Recover frag2",
		`hx-post="/admin/cluster/frag3/down"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the cluster view is missing %q", want)
		}
	}
	if strings.Contains(body, "/admin/cluster/frag2/down") {
		t.Error("a DOWN node should offer Recover, not Crash")
	}
}

func TestUnreachableNodeHasNoButton(t *testing.T) {
	peers := &fakePeers{errs: map[string]error{"frag3": errors.New("timeout")}}
	peers.results = map[string]status.Status{"central": upStatus("central")}
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, peers)
	_, body := page(t, s, "GET", "/fragments/cluster")
	if strings.Contains(body, "/admin/cluster/frag3/") {
		t.Error("an unreachable node cannot be controlled")
	}
}

func TestAdminClusterCrashesAPeerAndRerendersTheCards(t *testing.T) {
	events, err := eventlog.NewLog("central", 10)
	if err != nil {
		t.Fatal(err)
	}
	peers := threeNodes()
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, peers)
	s.events = events
	rec := send(s.Handler(), "POST", "/admin/cluster/frag3/down", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Crash central") {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	if peers.setDownRuns != 1 || peers.setDownRole != "frag3" || !peers.setDownFlag {
		t.Errorf("the peer got role=%q down=%v runs=%d", peers.setDownRole,
			peers.setDownFlag, peers.setDownRuns)
	}
	recent := events.Recent(5)
	if len(recent) != 1 || !strings.Contains(recent[0].Message, "frag3 to go DOWN") {
		t.Errorf("expected a NODE event, got %+v", recent)
	}
	send(s.Handler(), "POST", "/admin/cluster/frag2/up", "")
	if peers.setDownRole != "frag2" || peers.setDownFlag {
		t.Error("the up action should recover the node")
	}
}

func TestAdminClusterShowsTheErrorAsANotice(t *testing.T) {
	peers := threeNodes()
	peers.setDownErr = errors.New("peer frag3 refused")
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, peers)
	rec := send(s.Handler(), "POST", "/admin/cluster/frag3/down", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "peer frag3 refused") {
		t.Errorf("got %d %s", rec.Code, rec.Body.String())
	}
}

func TestAdminClusterRejectsBadInput(t *testing.T) {
	peers := threeNodes()
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, peers)
	for _, path := range []string{
		"/admin/cluster/mars/down", "/admin/cluster/frag2/explode", "/admin/cluster/CENTRAL/up",
	} {
		if rec := send(s.Handler(), "POST", path, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s: got %d, want 404", path, rec.Code)
		}
	}
	if peers.setDownRuns != 0 {
		t.Error("a bad request must not reach any peer")
	}
}

func TestAdminClusterNeedsTheSecretAndIsBlockedWhileThisNodeIsDown(t *testing.T) {
	peers := threeNodes()
	s := newPagesAPI(t, config.Config{ClusterSecret: testSecret}, &fakeLister{}, peers)
	if rec := send(s.Handler(), "POST", "/admin/cluster/frag3/down", ""); rec.Code != 401 {
		t.Errorf("without the secret: %d, want 401", rec.Code)
	}
	sendWithSecret(s.Handler(), "POST", "/admin/down", testSecret)
	rec := sendWithSecret(s.Handler(), "POST", "/admin/cluster/frag3/down", testSecret)
	if rec.Code != http.StatusServiceUnavailable || peers.setDownRuns != 0 {
		t.Errorf("while down: %d, runs %d", rec.Code, peers.setDownRuns)
	}
}

func TestClusterLogMergesNewestFirstAndReportsProblems(t *testing.T) {
	peers := &fakePeers{
		events: map[string][]eventlog.Event{
			"central": {eventAt(5, "central", "central middle"), eventAt(1, "central", "central old")},
			"frag2":   {eventAt(9, "frag2", "frag2 newest")},
		},
		eventErrs: map[string]error{"frag3": errors.New("connection refused")},
	}
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, peers)
	code, body := page(t, s, "GET", "/fragments/cluster-log")
	if code != http.StatusOK {
		t.Fatalf("got %d", code)
	}
	newest, middle, old := strings.Index(body, "frag2 newest"),
		strings.Index(body, "central middle"), strings.Index(body, "central old")
	if newest < 0 || !(newest < middle && middle < old) {
		t.Errorf("events are not merged newest first: %d %d %d", newest, middle, old)
	}
	if !strings.Contains(body, "frag3: connection refused") {
		t.Error("an unreachable node should be reported")
	}
}

func TestClusterLogEmptyAndWhileDown(t *testing.T) {
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, &fakePeers{})
	_, empty := page(t, s, "GET", "/fragments/cluster-log")
	if !strings.Contains(empty, "no events yet") {
		t.Error("an empty merged log should teach")
	}
	send(s.Handler(), "POST", "/admin/down", "")
	_, down := page(t, s, "GET", "/fragments/cluster-log")
	if !strings.Contains(down, "simulated crash") {
		t.Error("while down the cluster log should say it is unavailable")
	}
}

func TestMergeEventsCapsTheList(t *testing.T) {
	var events []eventlog.Event
	for index := 0; index < 10; index++ {
		events = append(events, eventAt(index, "central", "e"))
	}
	merged := mergeEvents([][]eventlog.Event{events, events}, 7)
	if len(merged) != 7 || !merged[0].Time.After(merged[6].Time) {
		t.Errorf("got %d events", len(merged))
	}
	if got := mergeEvents(nil, 5); got == nil || len(got) != 0 {
		t.Errorf("no input should give an empty list, got %#v", got)
	}
}

func TestInternalEventsEndpoint(t *testing.T) {
	events, err := eventlog.NewLog("central", 20)
	if err != nil {
		t.Fatal(err)
	}
	events.Add(eventlog.KindNode, "one")
	events.Add(eventlog.KindNode, "two")
	h, _ := newSecretAPI(t, testSecret)
	if rec := sendWithSecret(h, "GET", "/internal/events", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("without the secret: %d, want 401", rec.Code)
	}
	tmplServer := newPagesAPI(t, config.Config{}, &fakeLister{}, &fakePeers{})
	tmplServer.events = events
	rec := send(tmplServer.Handler(), "GET", "/internal/events?limit=1", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "two") ||
		strings.Contains(rec.Body.String(), "one") {
		t.Errorf("got %d %s", rec.Code, rec.Body.String())
	}
	send(tmplServer.Handler(), "POST", "/admin/down", "")
	if rec := send(tmplServer.Handler(), "GET", "/internal/events", ""); rec.Code != 200 {
		t.Errorf("events must stay readable while the node is down: %d", rec.Code)
	}
}

func TestParseEventLimit(t *testing.T) {
	if got, err := parseEventLimit(""); err != nil || got != defaultEventLimit {
		t.Errorf("default: %d, %v", got, err)
	}
	if got, err := parseEventLimit("200"); err != nil || got != 200 {
		t.Errorf("200: %d, %v", got, err)
	}
	for _, text := range []string{"0", "-1", "201", "abc", "1.5"} {
		if _, err := parseEventLimit(text); err == nil {
			t.Errorf("%q should be rejected", text)
		}
	}
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, &fakePeers{})
	if rec := send(s.Handler(), "GET", "/internal/events?limit=999", ""); rec.Code != 400 {
		t.Errorf("a bad limit should give 400, got %d", rec.Code)
	}
}

func TestPresenterModeKeepsItselfAcrossLinksAndCanBeToggled(t *testing.T) {
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, &fakePeers{})
	send(s.Handler(), "POST", "/admin/down", "")
	_, normal := page(t, s, "GET", "/")
	if strings.Contains(normal, `class="present"`) || !strings.Contains(normal, "?present=1") {
		t.Error("normal mode needs no class and offers the presenter toggle")
	}
	_, present := page(t, s, "GET", "/?present=1")
	if !strings.Contains(present, `<html lang="en" class="present">`) ||
		!strings.Contains(present, `href="/cluster?present=1"`) ||
		!strings.Contains(present, "Normal size") {
		t.Error("presenter mode should set the class, keep the links and offer a way back")
	}
	_, clusterPage := page(t, s, "GET", "/cluster?present=1")
	if !strings.Contains(clusterPage, `class="present"`) ||
		!strings.Contains(clusterPage, `href="/cluster"`) {
		t.Error("the cluster page should support presenter mode and its toggle")
	}
}

func TestHoldPresetsAreASelect(t *testing.T) {
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, &fakePeers{})
	send(s.Handler(), "POST", "/admin/down", "")
	_, body := page(t, s, "GET", "/")
	if !strings.Contains(body, `<select name="hold_ms" required>`) ||
		!strings.Contains(body, `<option value="5000">`) ||
		!strings.Contains(body, `<option value="0" selected>`) {
		t.Error("hold_ms should be a select with presets and 0 preselected")
	}
}

func TestStatusIncludesTheDefaultIsolation(t *testing.T) {
	s := newPagesAPI(t, config.Config{DefaultIsolation: "rc"}, &fakeLister{}, &fakePeers{})
	send(s.Handler(), "POST", "/admin/down", "")
	rec := send(s.Handler(), "GET", "/api/status", "")
	if decode(t, rec)["default_isolation"] != "rc" {
		t.Errorf("got %s", rec.Body.String())
	}
}

func TestInternalTripReturnsTheRow(t *testing.T) {
	row := rowsFrom(0, 1)[0]
	row.Version = 5
	lister := &fakeLister{getRow: row}
	s := newPagesAPI(t, config.Config{}, lister, &fakePeers{})
	rec := send(s.Handler(), "GET", "/internal/trips/77", "")
	body := decode(t, rec)
	trip, _ := body["trip"].(map[string]any)
	if rec.Code != http.StatusOK || trip["trip_id"] != 77.0 || trip["version"] != 5.0 ||
		body["node"] != "central" {
		t.Errorf("got %d %s", rec.Code, rec.Body.String())
	}
}

func TestInternalTripErrors(t *testing.T) {
	lister := &fakeLister{getErr: db.ErrNotFound}
	s := newPagesAPI(t, config.Config{}, lister, &fakePeers{})
	cases := map[string]int{
		"/internal/trips/5":   http.StatusNotFound,
		"/internal/trips/0":   http.StatusBadRequest,
		"/internal/trips/abc": http.StatusBadRequest,
	}
	for path, want := range cases {
		if rec := send(s.Handler(), "GET", path, ""); rec.Code != want {
			t.Errorf("%s: got %d, want %d", path, rec.Code, want)
		}
	}
	lister.getErr = errors.New("boom")
	if rec := send(s.Handler(), "GET", "/internal/trips/5", ""); rec.Code != 500 {
		t.Errorf("a database failure should give 500, got %d", rec.Code)
	}
}

func TestInternalTripNeedsTheSecretAndIsBlockedWhileDown(t *testing.T) {
	lister := &fakeLister{}
	s := newPagesAPI(t, config.Config{ClusterSecret: testSecret}, lister, &fakePeers{})
	if rec := send(s.Handler(), "GET", "/internal/trips/5", ""); rec.Code != 401 {
		t.Errorf("without the secret: %d, want 401", rec.Code)
	}
	if rec := sendWithSecret(s.Handler(), "GET", "/internal/trips/5", testSecret); rec.Code != 200 {
		t.Errorf("with the secret: %d, want 200", rec.Code)
	}
	sendWithSecret(s.Handler(), "POST", "/admin/down", testSecret)
	lister.callsCount = 0
	rec := sendWithSecret(s.Handler(), "GET", "/internal/trips/5", testSecret)
	if rec.Code != http.StatusServiceUnavailable || lister.callsCount != 0 {
		t.Errorf("while down: %d, calls %d", rec.Code, lister.callsCount)
	}
}
