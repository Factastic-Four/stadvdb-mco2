package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"stadvdb-mco2/internal/caserun"
	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/eventlog"
)

type fakeCaseHost struct {
	run     caserun.Run
	err     error
	started []string
}

func (host *fakeCaseHost) Start(_ context.Context, id string) (caserun.Run, error) {
	if host.err != nil {
		return caserun.Run{}, host.err
	}
	host.started = append(host.started, id)
	host.run = caserun.Run{ID: id, State: caserun.Running, Started: time.Now()}
	return host.run, nil
}

func (host *fakeCaseHost) Current(context.Context) (caserun.Run, error) {
	return host.run, host.err
}

func newCasesAPI(t *testing.T, host caseHost) *Server {
	t.Helper()
	return newPagesAPI(t, config.Config{}, &fakeLister{}, &fakePeers{}).WithCases(host)
}

func TestGivenUnknownCase_WhenRunning_ThenNotFoundAndNothingStarts(t *testing.T) {
	host := &fakeCaseHost{}
	rec := send(newCasesAPI(t, host).Handler(), "POST", "/admin/run-case/F10", "")
	if rec.Code != http.StatusNotFound || len(host.started) != 0 {
		t.Errorf("got %d, started %v, want 404 and nothing started", rec.Code, host.started)
	}
}

func TestGivenPendingCase_WhenRunning_ThenItIsRefusedAsPending(t *testing.T) {
	host := &fakeCaseHost{}
	rec := send(newCasesAPI(t, host).Handler(), "POST", "/admin/run-case/C2-RR", "")
	if rec.Code != http.StatusNotImplemented || decode(t, rec)["error"] != "C2-RR is pending #11" {
		t.Errorf("got %d %s", rec.Code, rec.Body.String())
	}
	if len(host.started) != 0 {
		t.Errorf("a pending case started: %v", host.started)
	}
}

func TestGivenTheIndexPage_WhenRendered_ThenOnlyC2ButtonsAreDisabledAndMarkedPending(t *testing.T) {
	s := newCasesAPI(t, &fakeCaseHost{})
	send(s.Handler(), "POST", "/admin/down", "")
	_, body := page(t, s, "GET", "/")
	for _, level := range []string{"RU", "RC", "RR", "SER"} {
		if !strings.Contains(body, `disabled title="pending #11">C2-`+level+`<`) {
			t.Errorf("C2-%s should be disabled", level)
		}
		if strings.Contains(body, "/admin/run-case/C2-"+level) {
			t.Errorf("C2-%s must not post anything", level)
		}
	}
	if strings.Count(body, "disabled title=") != 4 || !strings.Contains(body, "pending #11</small>") {
		t.Error("exactly the four C2 buttons should be disabled, with a visible note")
	}
	for _, want := range []string{"/admin/run-case/F5", "/admin/run-case/F9", "/admin/run-case/A2-RR",
		"needs direct database access", "/fragments/case-run"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page is missing %q", want)
		}
	}
}

func TestGivenARunIsActive_WhenRunningAnother_ThenConflictWithAClearMessage(t *testing.T) {
	host := &fakeCaseHost{err: fmt.Errorf("%w: F1 (started 12:00:00); wait for it to finish", caserun.ErrBusy)}
	rec := send(newCasesAPI(t, host).Handler(), "POST", "/admin/run-case/F3", "")
	message, _ := decode(t, rec)["error"].(string)
	if rec.Code != http.StatusConflict || !strings.Contains(message, "already running") || !strings.Contains(message, "F1") {
		t.Errorf("got %d %q, want 409 naming the running case", rec.Code, message)
	}
}

func TestGivenCentralIsBusy_WhenAFragmentForwards_ThenTheSameConflictAndMessageComeBack(t *testing.T) {
	const message = "a case is already running: F1 (started 12:00:00); wait for it to finish"
	central := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(config.ClusterSecretHeader) != testSecret {
			t.Errorf("forwarded without the cluster secret")
		}
		writeError(w, http.StatusConflict, message)
	}))
	defer central.Close()
	fragment := newPagesAPI(t, config.Config{}, &fakeLister{}, nil)
	fragment.cfg = config.Config{Role: config.RoleFrag2, PeerCentralURL: central.URL, ClusterSecret: testSecret}
	fragment.cases = fragment.defaultCases()

	rec := sendWithSecret(fragment.Handler(), "POST", "/admin/run-case/F3", testSecret)

	if rec.Code != http.StatusConflict || decode(t, rec)["error"] != message {
		t.Errorf("got %d %s, want central's 409 and message", rec.Code, rec.Body.String())
	}
}

func TestGivenCentralIsUnreachable_WhenAFragmentShowsTheRun_ThenTheProblemIsStated(t *testing.T) {
	fragment := newPagesAPI(t, config.Config{}, &fakeLister{}, &fakePeers{})
	fragment.cfg = config.Config{Role: config.RoleFrag2, PeerCentralURL: "http://127.0.0.1:1"}
	fragment.cases = fragment.defaultCases()

	_, body := page(t, fragment, "GET", "/fragments/case-run")

	if !strings.Contains(body, "cannot read the run from Central") {
		t.Errorf("the page must say it cannot show the result, got %q", body)
	}
}

func TestGivenNoDatabaseSettings_WhenRunningADatabaseCase_ThenAClearErrorNamesThem(t *testing.T) {
	manager := caserun.NewManager(caserun.Options{
		Binary: "true", CentralURL: "http://c", Frag2URL: "http://2", Frag3URL: "http://3",
		Lookup: func(string) string { return "" },
	}, nil)
	rec := send(newCasesAPI(t, localCases{manager}).Handler(), "POST", "/admin/run-case/F7", "")
	message, _ := decode(t, rec)["error"].(string)
	if rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("got %d %q, want 412", rec.Code, message)
	}
	for _, want := range []string{"F7 needs direct database access", "CENTRAL_DSN", "FRAG2_DSN", "FRAG3_DSN"} {
		if !strings.Contains(message, want) {
			t.Errorf("message %q is missing %q", message, want)
		}
	}
}

func TestGivenCentralIsFlaggedDown_WhenUsingTheRunPanel_ThenStartingAndReadingStillWork(t *testing.T) {
	host := &fakeCaseHost{}
	s := newCasesAPI(t, host)
	send(s.Handler(), "POST", "/admin/down", "")

	started := send(s.Handler(), "POST", "/admin/run-case/F1", "")
	current := send(s.Handler(), "GET", "/internal/case-run", "")
	panel := send(s.Handler(), "GET", "/fragments/case-run", "")

	if started.Code != http.StatusAccepted || current.Code != http.StatusOK || panel.Code != http.StatusOK {
		t.Errorf("got %d, %d, %d, want 202, 200, 200", started.Code, current.Code, panel.Code)
	}
	if !strings.Contains(panel.Body.String(), "F1: RUNNING") {
		t.Errorf("the panel should show the run, got %q", panel.Body.String())
	}
}

func TestGivenEventsAroundARun_WhenFiltering_ThenOnlyThoseDuringItRemainOldestFirst(t *testing.T) {
	start := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	run := caserun.Run{Started: start, Finished: start.Add(10 * time.Second)}
	newestFirst := []eventlog.Event{
		{Time: start.Add(time.Minute), Message: "after"},
		{Time: start.Add(5 * time.Second), Message: "second"},
		{Time: start.Add(time.Second), Message: "first"},
		{Time: start.Add(-time.Minute), Message: "before"},
	}

	got := eventsDuring(newestFirst, run)

	if len(got) != 2 || got[0].Message != "first" || got[1].Message != "second" {
		t.Errorf("got %+v, want first then second", got)
	}
}
