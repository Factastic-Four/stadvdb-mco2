package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"stadvdb-mco2/internal/harness"
)

func TestGivenResultsFromBeforeTheLoadFields_WhenLoading_ThenEveryOldFieldSurvives(t *testing.T) {
	old := `[{"case_id":"C1-RU","kind":"concurrency","name":"concurrent reads","isolation":"READ UNCOMMITTED",
		"run":2,"started":"2026-11-25T19:55:41+08:00","duration":"6.5s","outcome":"PASS","duration_ms":6524,
		"deadlocks":1,"lock_timeouts":2,"values_seen":["a"],"final_values":{"k":"v"},
		"versions_by_node":{"central":{"5":3}},"converged":true,"notes":["n"]}]`

	var results []Result
	if err := json.Unmarshal([]byte(old), &results); err != nil {
		t.Fatal(err)
	}

	got := results[0]
	if got.CaseID != "C1-RU" || got.Run != 2 || got.DurationMS != 6524 || got.Deadlocks != 1 ||
		got.LockTimeouts != 2 || got.VersionsByNode["central"][5] != 3 || !got.Converged || got.Notes[0] != "n" {
		t.Errorf("old fields changed: %+v", got)
	}
	if got.LoadStats != nil {
		t.Errorf("an old result must have no load numbers, got %+v", got.LoadStats)
	}
}

func TestGivenAResult_WhenEncoding_ThenLoadFieldsAppearOnlyForLoadRunsAndKeepZeros(t *testing.T) {
	names := []string{"tps_all", "tps_writes", "reads", "writes", "errors_1213", "errors_1205",
		"total_409", "other_errors", "pending_at_stop", "drain_ms"}
	plain, _ := json.Marshal(Result{CaseID: "C1-RU"})
	loaded, _ := json.Marshal(Result{CaseID: "V1-RU", LoadStats: &LoadStats{}})
	for _, name := range names {
		if strings.Contains(string(plain), `"`+name+`"`) {
			t.Errorf("%s must not appear on a result without load", name)
		}
		if !strings.Contains(string(loaded), `"`+name+`":0`) {
			t.Errorf("%s must appear even when zero: %s", name, loaded)
		}
	}
}

func TestGivenLoadNumbers_WhenWritingCSVCells_ThenThereIsOneCellPerLoadColumn(t *testing.T) {
	cells := loadCells(&LoadStats{TPSAll: 12.5, Reads: 3, DrainMS: 40})
	if len(cells) != loadColumns || cells[0] != "12.50" || cells[2] != "3" || cells[9] != "40" {
		t.Errorf("cells %q", cells)
	}
	if empty := loadCells(nil); len(empty) != loadColumns || strings.Join(empty, "") != "" {
		t.Errorf("empty cells %q", empty)
	}
	if len(csvRow(Result{})) != len(csvHeader) {
		t.Errorf("row has %d cells, header %d", len(csvRow(Result{})), len(csvHeader))
	}
}

func TestGivenTurns_WhenPickingOperations_ThenHalfAreWritesAndEveryTripGetsBoth(t *testing.T) {
	writes, reads := map[int]int{}, map[int]int{}
	for client := range loadClients {
		for turn := range 120 {
			if write, trip := operationFor(client, turn, 6); write {
				writes[trip]++
			} else {
				reads[trip]++
			}
		}
	}
	for trip := range 6 {
		if writes[trip] == 0 || writes[trip] != reads[trip] {
			t.Errorf("trip %d: %d writes, %d reads, want equal and above zero", trip, writes[trip], reads[trip])
		}
	}
}

func TestGivenAnswers_WhenRecording_ThenEachIsCountedByKind(t *testing.T) {
	recorder := newRecorder()
	load := newLoadRun(newSession(context.Background(), Env{}, recorder, serializable), true, time.Second)
	conflict := func(message string) harness.Response {
		return harness.Response{StatusCode: http.StatusConflict, Error: message}
	}
	load.record(harness.Response{StatusCode: 200}, 1, true)
	load.record(harness.Response{StatusCode: 200}, 1, false)
	load.record(conflict("deadlock: Error 1213"), 1, true)
	load.record(conflict("lock wait timeout: Error 1205"), 1, true)
	load.record(conflict("duplicate"), 1, true)
	load.record(harness.Response{StatusCode: 500, Error: "boom"}, 1, false)
	load.finishStats(2*time.Second, 7, 40*time.Millisecond)

	var result Result
	recorder.apply(&result)
	want := LoadStats{TPSAll: 1, TPSWrites: 0.5, Reads: 1, Writes: 1, Errors1213: 1, Errors1205: 1,
		Total409: 3, OtherErrors: 1, PendingAtStop: 7, DrainMS: 40}
	if result.LoadStats == nil || *result.LoadStats != want {
		t.Errorf("got %+v, want %+v", result.LoadStats, want)
	}
	if result.Deadlocks != 1 || result.LockTimeouts != 1 || load.committed[1] != 1 {
		t.Errorf("deadlocks %d, lock timeouts %d, committed %v", result.Deadlocks, result.LockTimeouts, load.committed)
	}
}

func TestGivenBothVariants_WhenDriving_ThenEveryCallOptsOutOfRetryAndWritesChooseTheLock(t *testing.T) {
	for _, lock := range []bool{true, false} {
		var mutex sync.Mutex
		queries := map[string][]url.Values{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			action := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			mutex.Lock()
			queries[action] = append(queries[action], r.URL.Query())
			mutex.Unlock()
			w.Write([]byte(`{"version":1}`))
		}))
		env := Env{CentralURL: server.URL, Frag2URL: server.URL, Frag3URL: server.URL,
			Client: harness.NewClient("", time.Second)}
		load := newLoadRun(newSession(context.Background(), env, newRecorder(), serializable), lock, 0)

		load.drive([]harness.Trip{{TripID: 1}, {TripID: 2}}, time.Now().Add(50*time.Millisecond))
		server.Close()

		if len(queries["read"]) == 0 || len(queries["update"]) == 0 {
			t.Fatalf("lock=%t: reads %d, updates %d", lock, len(queries["read"]), len(queries["update"]))
		}
		for _, query := range append(queries["read"], queries["update"]...) {
			if query.Get("retry") != "false" {
				t.Fatalf("lock=%t: a call without retry=false: %v", lock, query)
			}
		}
		for _, query := range queries["update"] {
			if query.Get("lock") != map[bool]string{true: "true", false: "false"}[lock] {
				t.Fatalf("lock=%t: update query %v", lock, query)
			}
		}
	}
}

func TestGivenCommittedDeltas_WhenTheFareMovedLess_ThenTheDifferenceIsLost(t *testing.T) {
	before, final := harness.Trip{FareAmount: 10}, harness.Trip{FareAmount: 17}
	if got := lostUpdates(before, final, 10); got != 3 {
		t.Errorf("got %d lost, want 3", got)
	}
	if got := lostUpdates(before, final, 7); got != 0 {
		t.Errorf("got %d lost, want 0", got)
	}
}

func TestGivenTheLoadLimits_WhenAdded_ThenOneRunFitsTheWebTimeLimit(t *testing.T) {
	const webLimit, setupAndCheckAllowance = 3 * time.Minute, 30 * time.Second
	if loadDuration+loadDrainLimit+setupAndCheckAllowance > webLimit {
		t.Errorf("load %v + drain %v leaves too little of %v", loadDuration, loadDrainLimit, webLimit)
	}
}
