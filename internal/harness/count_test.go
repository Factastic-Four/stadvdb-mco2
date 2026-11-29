package harness

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"stadvdb-mco2/internal/status"
)

const shortCountWait = 600 * time.Millisecond

func timedOutReply(t *testing.T) string {
	t.Helper()
	encoded, err := json.Marshal(status.Status{Up: true, Error: context.DeadlineExceeded.Error()})
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func expectUnavailable(t *testing.T, env Env) {
	t.Helper()
	env.CountWait = shortCountWait
	report := Converge(context.Background(), env, nil)
	text := joinedMismatches(report)
	if report.Converged || !strings.Contains(text, "row count unavailable on central") ||
		strings.Contains(text, "row counts differ") || len(report.RowCounts) != 0 {
		t.Errorf("got converged=%v counts=%v:\n%s", report.Converged, report.RowCounts, text)
	}
}

func TestTimedOutCountIsNeverZeroAndNeverConverges(t *testing.T) {
	reply := timedOutReply(t)
	if strings.Contains(reply, "row_count") {
		t.Fatalf("an unknown count must be omitted: %s", reply)
	}
	env := outboxEnv(t, reply, reply, reply)
	expectUnavailable(t, env)
	empty, err := OutboxEmpty(context.Background(), env)
	if empty || err == nil || !strings.Contains(err.Error(), "row count unavailable on central") {
		t.Errorf("an unknown outbox is not empty: %v, %v", empty, err)
	}
}

func TestKnownZeroCountIsStillSent(t *testing.T) {
	encoded, err := json.Marshal(status.Status{Up: true, DBOK: true})
	if err != nil || !strings.Contains(string(encoded), `"row_count":0`) {
		t.Errorf("got %s, %v", encoded, err)
	}
}

func TestTimedOutStatusCallNeverConverges(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		time.Sleep(200 * time.Millisecond)
	}))
	defer server.Close()
	env := Env{
		CentralURL: server.URL, Frag2URL: server.URL, Frag3URL: server.URL,
		Client: NewClient(testSecret, 50*time.Millisecond),
	}
	expectUnavailable(t, env)
}

func TestKnownStatusRetriesUntilTheCountIsKnown(t *testing.T) {
	var calls atomic.Int32
	unknown := timedOutReply(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Write([]byte(unknown))
			return
		}
		w.Write([]byte(`{"up":true,"db_ok":true,"row_count":7}`))
	}))
	defer server.Close()
	env := Env{CentralURL: server.URL, Client: newTestClient(), CountWait: 5 * time.Second}
	result, response, err := env.KnownStatus(context.Background(), "central")
	if err != nil || !response.OK() || result.RowCount != 7 || calls.Load() != 2 {
		t.Errorf("got %+v after %d calls, %v", result, calls.Load(), err)
	}
}
