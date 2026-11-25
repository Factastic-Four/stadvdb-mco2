package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/fragment"
	"stadvdb-mco2/internal/harness"
	"stadvdb-mco2/internal/peer"
)

func caseIDsOf(list []Case) []string {
	ids := []string{}
	for _, c := range list {
		ids = append(ids, c.ID)
	}
	return ids
}

func TestGivenCases_WhenListing_ThenEveryOneIsImplementedInTheTestPlanOrder(t *testing.T) {
	all := cases()
	if len(all) != 37 {
		t.Fatalf("got %d cases, want 37", len(all))
	}
	for _, current := range all {
		if current.Run == nil {
			t.Errorf("%s has nothing to run", current.ID)
		}
	}
	if all[0].ID != "C1-RU" || all[19].ID != "F8" || all[20].ID != "F9" ||
		all[21].ID != "A1-RC" || all[24].ID != "A2-RR" ||
		all[25].ID != "C2R-RU" || all[28].ID != "C2R-SER" ||
		all[29].ID != "V1-RU" || all[33].ID != "V1L-RU" || all[36].ID != "V1L-SER" {
		t.Errorf("unexpected order: %v", caseIDsOf(all))
	}
}

func TestSelectCases(t *testing.T) {
	all := cases()
	if got, err := selectCases(all, ""); err != nil || len(got) != 37 {
		t.Errorf("empty -only: %d cases, %v", len(got), err)
	}
	got, err := selectCases(all, " F1 , C3-SER,C1-RU,C1-RU ")
	if err != nil || !reflect.DeepEqual(caseIDsOf(got), []string{"C1-RU", "C3-SER", "F1"}) {
		t.Errorf("got %v, %v", caseIDsOf(got), err)
	}
}

func TestSelectCasesRejectsUnknownIDs(t *testing.T) {
	_, err := selectCases(cases(), "C1-RU,C9-XX,nope")
	if err == nil {
		t.Fatal("unknown ids should be rejected")
	}
	for _, want := range []string{`"C9-XX"`, `"nope"`, "choose from", "C1-RU", "F4"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the message lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), `"C1-RU",`) {
		t.Error("a valid id must not be listed as unknown")
	}
}

var urlSettings = []string{
	"CENTRAL_URL=http://c", "FRAG2_URL=http://2", "FRAG3_URL=http://3", "CRASH_MODE=docker",
}

func TestParseOptionsDefaultsComeFromTheSettings(t *testing.T) {
	opts, err := parseOptions(nil, urlSettings, &bytes.Buffer{})
	if err != nil || opts.central != "http://c" || opts.runs != 3 || opts.outDir != "results" ||
		opts.crashMode != "docker" || opts.only != "" || opts.timeout != defaultTimeout {
		t.Errorf("got %+v, %v", opts, err)
	}
}

func TestParseOptionsFlagsOverride(t *testing.T) {
	args := []string{"-only", "C1-RU", "-runs", "5", "-crash-mode", "flag", "-central", "http://x",
		"-out", "somewhere", "-timeout", "2s"}
	opts, err := parseOptions(args, urlSettings, &bytes.Buffer{})
	if err != nil || opts.only != "C1-RU" || opts.runs != 5 || opts.crashMode != "flag" ||
		opts.central != "http://x" || opts.outDir != "somewhere" || opts.timeout != 2*time.Second {
		t.Errorf("got %+v, %v", opts, err)
	}
}

func TestParseOptionsRejectsBadValues(t *testing.T) {
	cases := map[string][]string{
		"runs":       {"-runs", "0"},
		"negative":   {"-runs", "-2"},
		"timeout":    {"-timeout", "0s"},
		"crash mode": {"-crash-mode", "explode"},
		"unknown":    {"-nope"},
	}
	for name, args := range cases {
		if _, err := parseOptions(args, urlSettings, &bytes.Buffer{}); err == nil {
			t.Errorf("%s should be rejected", name)
		}
	}
	if _, err := parseOptions(nil, nil, &bytes.Buffer{}); err == nil ||
		!strings.Contains(err.Error(), "CENTRAL_URL") {
		t.Errorf("missing URLs should name the variable: %v", err)
	}
}

func TestNewEnvWiresTheClientAndTheController(t *testing.T) {
	opts := options{central: "http://c", frag2: "http://2", frag3: "http://3", timeout: time.Second}
	env, err := newEnv(opts, "secret", func(string) string { return "" })
	if err != nil || env.Client == nil || env.Crash == nil || env.CentralURL != "http://c" {
		t.Errorf("got %+v, %v", env, err)
	}
	opts.crashMode = "docker"
	if _, err := newEnv(opts, "", func(string) string { return "" }); err == nil {
		t.Error("docker mode without container names should fail")
	}
}

func TestRecorderCountsAndApplies(t *testing.T) {
	rec := newRecorder()
	rec.CountConflict(harness.Response{StatusCode: 409, Error: "Error 1213 (40001): Deadlock"})
	rec.CountConflict(harness.Response{StatusCode: 409, Error: "Error 1205 (HY000): timeout"})
	rec.CountConflict(harness.Response{StatusCode: 500, Error: "Error 1213"})
	rec.SeeValue("fare=10")
	rec.SeeValue("fare=99")
	rec.SetFinal("central", "99")
	rec.Note("slow %d", 7)
	rec.SetConvergence(harness.ConvergenceReport{
		Converged:  false,
		Mismatches: []string{"trip 5 differs"},
		Versions:   map[string]map[int64]int{"central": {5: 2}},
	})
	var result Result
	rec.apply(&result)
	if result.Deadlocks != 1 || result.LockTimeouts != 1 || result.Converged ||
		!reflect.DeepEqual(result.ValuesSeen, []string{"fare=10", "fare=99"}) ||
		result.FinalValues["central"] != "99" || result.VersionsByNode["central"][5] != 2 ||
		!reflect.DeepEqual(result.Notes, []string{"slow 7", "mismatch: trip 5 differs"}) {
		t.Errorf("got %+v", result)
	}
}

func TestRecorderEmptyGivesNonNilCollections(t *testing.T) {
	var result Result
	newRecorder().apply(&result)
	if result.ValuesSeen == nil || result.Notes == nil || result.FinalValues == nil ||
		result.VersionsByNode == nil {
		t.Errorf("empty recorder left nil collections: %+v", result)
	}
}

func TestRecorderIsSafeForConcurrentUse(t *testing.T) {
	rec := newRecorder()
	var group sync.WaitGroup
	for worker := 0; worker < 20; worker++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for index := 0; index < 50; index++ {
				rec.SeeValue("v")
				rec.Note("n")
				rec.SetFinal("k", "v")
				rec.CountConflict(harness.Response{StatusCode: 409, Error: "1213"})
			}
		}()
	}
	group.Wait()
	var result Result
	rec.apply(&result)
	if len(result.ValuesSeen) != 1000 || result.Deadlocks != 1000 {
		t.Errorf("got %d values, %d deadlocks", len(result.ValuesSeen), result.Deadlocks)
	}
}

func TestAblationWriteSendsTheLockChoice(t *testing.T) {
	var queries []url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query())
		w.Write([]byte(`{"version":2}`))
	}))
	defer server.Close()
	a := &ablation{
		session: newSession(context.Background(), Env{CentralURL: server.URL}, newRecorder(),
			"READ COMMITTED"),
		client: peer.NewClient(config.Config{}),
	}
	for _, lock := range []bool{true, false} {
		a.lock = lock
		if response := a.write(5, map[string]any{"fare_amount": 1}); !response.OK() {
			t.Fatalf("write failed: %+v", response)
		}
	}
	if len(queries) != 2 || queries[0].Get("lock") != "true" || queries[1].Get("lock") != "false" ||
		queries[1].Get("isolation") != "READ COMMITTED" {
		t.Errorf("got %v", queries)
	}
}

func TestRunCaseOutcomes(t *testing.T) {
	ok := Case{ID: "X1", Kind: "concurrency", Isolation: "READ COMMITTED",
		Run: func(ctx context.Context, env Env, rec *Recorder) error {
			rec.SeeValue("seen")
			rec.SetConvergence(harness.ConvergenceReport{Converged: true})
			time.Sleep(15 * time.Millisecond)
			return nil
		}}
	result := runCase(context.Background(), ok, 2, Env{})
	if result.Outcome != "PASS" || result.Run != 2 || !result.Converged ||
		result.ValuesSeen[0] != "seen" || result.DurationMS < 10 || result.Duration == "" {
		t.Errorf("pass: %+v", result)
	}
	stub := Case{ID: "X2", Run: func(context.Context, Env, *Recorder) error {
		return errNotImplemented
	}}
	if got := runCase(context.Background(), stub, 1, Env{}); got.Outcome != "NOT_IMPLEMENTED" {
		t.Errorf("stub: %+v", got)
	}
	failing := Case{ID: "X3", Run: func(context.Context, Env, *Recorder) error {
		return errors.New("boom")
	}}
	got := runCase(context.Background(), failing, 1, Env{})
	if got.Outcome != "FAIL" || got.Detail != "boom" {
		t.Errorf("fail: %+v", got)
	}
}

func TestFlattenHelpersAreSortedAndStable(t *testing.T) {
	if got := flattenList([]string{"a", "b"}); got != "a | b" {
		t.Errorf("list: %q", got)
	}
	mapped := flattenMap(map[string]string{"frag2": "2", "central": "1"})
	if mapped != "central=1; frag2=2" {
		t.Errorf("map: %q", mapped)
	}
	versions := map[string]map[int64]int{"frag2": {7: 1, 5: 3}, "central": {5: 3}}
	if got := flattenVersions(versions); got != "central:5=3; frag2:5=3; frag2:7=1" {
		t.Errorf("versions: %q", got)
	}
	if flattenList(nil) != "" || flattenMap(nil) != "" || flattenVersions(nil) != "" {
		t.Error("empty inputs should flatten to an empty string")
	}
}

func sampleResult() Result {
	return Result{
		CaseID: "C2-RC", Kind: "concurrency", Name: "read + write", Isolation: "READ COMMITTED",
		Run: 3, Started: time.Date(2025, 7, 4, 10, 0, 0, 0, time.UTC), Duration: "1.5s",
		DurationMS: 1500, Outcome: "FAIL", Detail: "saw 99, wanted 10",
		Deadlocks: 2, LockTimeouts: 1, ValuesSeen: []string{"10", "99"},
		FinalValues:    map[string]string{"central": "99"},
		VersionsByNode: map[string]map[int64]int{"central": {5: 2}}, Converged: true,
		Notes: []string{"first"},
	}
}

func TestCSVHasTheExpectedHeaderAndFlattenedRow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.csv")
	if err := writeCSV(path, []Result{sampleResult()}); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	rows, err := csv.NewReader(file).ReadAll()
	if err != nil || len(rows) != 2 {
		t.Fatalf("got %d rows, %v", len(rows), err)
	}
	wantHeader := "case_id,kind,name,isolation,run,started,duration,duration_ms,outcome,detail," +
		"deadlocks,lock_timeouts,values_seen,final_values,versions_by_node,converged,notes," +
		"tps_all,tps_writes,reads,writes,errors_1213,errors_1205,total_409,other_errors,pending_at_stop,drain_ms"
	if strings.Join(rows[0], ",") != wantHeader {
		t.Errorf("header: %s", strings.Join(rows[0], ","))
	}
	want := []string{"C2-RC", "concurrency", "read + write", "READ COMMITTED", "3",
		"2025-07-04T10:00:00Z", "1.5s", "1500", "FAIL", "saw 99, wanted 10", "2", "1",
		"10 | 99", "central=99", "central:5=2", "true", "first", "", "", "", "", "", "", "", "", "", ""}
	if !reflect.DeepEqual(rows[1], want) {
		t.Errorf("row:\n got %q\nwant %q", rows[1], want)
	}
}

func TestCSVEscapesCommasQuotesAndNewlines(t *testing.T) {
	tricky := sampleResult()
	tricky.Name = `has "quotes", commas`
	tricky.Detail = "line one\nline two, with comma"
	tricky.Notes = []string{`note "a"`, "note, b"}
	path := filepath.Join(t.TempDir(), "tricky.csv")
	if err := writeCSV(path, []Result{tricky, sampleResult()}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), `"has ""quotes"", commas"`) {
		t.Fatalf("quotes were not escaped: %s", raw)
	}
	rows, err := csv.NewReader(bytes.NewReader(raw)).ReadAll()
	if err != nil || len(rows) != 3 {
		t.Fatalf("the file is not valid CSV: %d rows, %v", len(rows), err)
	}
	if rows[1][2] != tricky.Name || rows[1][9] != tricky.Detail ||
		rows[1][16] != `note "a" | note, b` || len(rows[1]) != len(csvHeader) {
		t.Errorf("the values did not survive a round trip: %q", rows[1])
	}
}

func TestJSONKeepsOldFieldsAndAddsTheNewOnes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.json")
	if err := writeJSON(path, []Result{sampleResult()}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil || len(rows) != 1 {
		t.Fatalf("got %v, %v", rows, err)
	}
	for _, key := range []string{"case_id", "kind", "name", "isolation", "run", "started",
		"duration", "outcome", "detail", "duration_ms", "deadlocks", "lock_timeouts",
		"values_seen", "final_values", "versions_by_node", "converged", "notes"} {
		if _, found := rows[0][key]; !found {
			t.Errorf("the JSON lacks %q", key)
		}
	}
}

func TestRunWritesLogJSONAndCSVForTheSelectedCases(t *testing.T) {
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	args := []string{"-central", "http://c", "-frag2", "http://2", "-frag3", "http://3",
		"-only", "C2-RU,C2-RC", "-runs", "2", "-out", dir, "-crash-mode", "flag"}
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code %d: %s", code, stderr.String())
	}
	for _, extension := range []string{".log", ".json", ".csv"} {
		matches, _ := filepath.Glob(filepath.Join(dir, "*"+extension))
		if len(matches) != 1 {
			t.Fatalf("expected one %s file, got %v", extension, matches)
		}
	}
	csvFiles, _ := filepath.Glob(filepath.Join(dir, "*.csv"))
	file, _ := os.Open(csvFiles[0])
	defer file.Close()
	rows, err := csv.NewReader(file).ReadAll()
	if err != nil || len(rows) != 5 {
		t.Fatalf("want a header and 4 runs, got %d rows, %v", len(rows), err)
	}
	if !strings.Contains(stdout.String(), "FAIL") {
		t.Errorf("unreachable nodes must be reported as FAIL, got: %s", stdout.String())
	}
}

func TestRunRejectsUnknownCaseIDsWithoutWritingFiles(t *testing.T) {
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	args := []string{"-central", "http://c", "-frag2", "http://2", "-frag3", "http://3",
		"-only", "C9-ZZ", "-out", dir}
	if code := run(args, &stdout, &stderr); code != 2 {
		t.Errorf("exit code %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), `unknown case id "C9-ZZ"`) {
		t.Errorf("stderr: %s", stderr.String())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("files were written: %v", entries)
	}
}

func TestRunRejectsABadCrashMode(t *testing.T) {
	var stdout, stderr bytes.Buffer
	args := []string{"-central", "http://c", "-frag2", "http://2", "-frag3", "http://3",
		"-crash-mode", "explode", "-out", t.TempDir()}
	code := run(args, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "CRASH_MODE") {
		t.Errorf("exit code %d: %s", code, stderr.String())
	}
}

func TestLogLine(t *testing.T) {
	line := logLine(sampleResult())
	for _, want := range []string{"2025-07-04T10:00:00Z", "C2-RC", "READ COMMITTED", "run=3", "FAIL"} {
		if !strings.Contains(line, want) {
			t.Errorf("the log line lacks %q: %s", want, line)
		}
	}
}

func TestGivenReadResponses_WhenCheckingMatch_ThenOnlyMatchingRowsPass(t *testing.T) {
	expected := harness.Trip{
		TripID: 5, TaxiType: 1, PickupDatetime: "2025-03-10 12:00:00",
		PULocationID: 100, FareAmount: 10, PickupMonth: 3, Version: 1,
	}
	matching := expected
	stale := expected
	stale.Version = 2

	cases := []struct {
		name      string
		elapsed   time.Duration
		responses []harness.Response
		wantErr   string
	}{
		{
			name:    "matching concurrent reads pass",
			elapsed: 2 * time.Second,
			responses: []harness.Response{
				{StatusCode: http.StatusOK, Body: harness.Body{Trip: &matching}},
				{StatusCode: http.StatusOK, Body: harness.Body{Trip: &matching}},
			},
		},
		{
			name:    "error response fails",
			elapsed: time.Second,
			responses: []harness.Response{
				{StatusCode: http.StatusServiceUnavailable, Error: "down"},
			},
			wantErr: "reader 1 failed",
		},
		{
			name:    "missing trip body fails",
			elapsed: time.Second,
			responses: []harness.Response{
				{StatusCode: http.StatusOK},
			},
			wantErr: "without a trip",
		},
		{
			name:    "mismatched trip fails",
			elapsed: time.Second,
			responses: []harness.Response{
				{StatusCode: http.StatusOK, Body: harness.Body{Trip: &stale}},
			},
			wantErr: "reader 1 saw",
		},
		{
			name:    "serialized reads fail",
			elapsed: minOverlapped,
			responses: []harness.Response{
				{StatusCode: http.StatusOK, Body: harness.Body{Trip: &matching}},
			},
			wantErr: "serialized",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := checkConcurrentReads(expected, testCase.elapsed, testCase.responses)
			if testCase.wantErr == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if testCase.wantErr != "" && (err == nil || !strings.Contains(err.Error(), testCase.wantErr)) {
				t.Fatalf("got %v, want error containing %q", err, testCase.wantErr)
			}
		})
	}
}

func TestGivenThreeRuns_WhenPlanningRestarts_ThenEachRunUsesAnotherOrderAndThenRepeats(t *testing.T) {
	names := []string{planFor(0).name, planFor(1).name, planFor(2).name}
	if want := []string{"central first", "fragments first", "all at once"}; !reflect.DeepEqual(names, want) {
		t.Errorf("got %v, want %v", names, want)
	}
	if planFor(3).name != planFor(0).name {
		t.Errorf("run 4 uses %q, want it to repeat %q", planFor(3).name, planFor(0).name)
	}
}

func TestGivenEveryRestartPlan_WhenExpandingItsGroups_ThenEachNodeStartsExactlyOnce(t *testing.T) {
	for _, plan := range restartPlans {
		starts := map[string]int{}
		for _, group := range plan.groups {
			for _, role := range group {
				starts[role]++
			}
		}
		for _, role := range harness.Roles {
			if starts[role] != 1 {
				t.Errorf("%s: %s starts %d times, want 1", plan.name, role, starts[role])
			}
		}
	}
}

func TestGivenAStoredRow_WhenJudgingTheAcknowledgedWrite_ThenLossAndUnexplainedStatesFail(t *testing.T) {
	acknowledged := harness.Trip{TripID: 1, Version: 3, FareAmount: 30}
	cases := []struct {
		name       string
		unanswered int
		stored     harness.Trip
		wantErr    string
	}{
		{"same state passes", 0, harness.Trip{Version: 3, FareAmount: 30}, ""},
		{"older version is a lost write", 0, harness.Trip{Version: 2, FareAmount: 20}, "lost committed write"},
		{"same version other fare is a lost value", 0, harness.Trip{Version: 3, FareAmount: 31}, "lost committed value"},
		{"newer version without an unclear write fails", 0, harness.Trip{Version: 4, FareAmount: 40}, "unexplained version"},
		{"newer version explained by an unclear write passes", 1, harness.Trip{Version: 4, FareAmount: 40}, ""},
		{"too new even with one unclear write fails", 1, harness.Trip{Version: 5, FareAmount: 50}, "unexplained version"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := judgeCommitted(committedTrip{trip: acknowledged, unanswered: testCase.unanswered}, testCase.stored)
			switch {
			case testCase.wantErr == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case testCase.wantErr != "" && (err == nil || !strings.Contains(err.Error(), testCase.wantErr)):
				t.Errorf("got %v, want an error containing %q", err, testCase.wantErr)
			}
		})
	}
}

func TestGivenWriteAnswers_WhenDecidingIfTheyMayHaveCommitted_ThenOnlyClearRefusalsAreRuledOut(t *testing.T) {
	cases := map[int]bool{
		http.StatusServiceUnavailable: false, http.StatusNotFound: false,
		0: true, http.StatusInternalServerError: true, http.StatusGatewayTimeout: true,
	}
	for status, want := range cases {
		response := harness.Response{StatusCode: status, Error: "failed"}
		if got := mayHaveCommitted(response); got != want {
			t.Errorf("status %d: got %v, want %v", status, got, want)
		}
	}
}

func TestGivenWriterRoles_WhenListingMonths_ThenEveryMonthIsOneTheNodeHolds(t *testing.T) {
	for _, role := range []string{config.RoleFrag2, config.RoleFrag3} {
		for _, month := range writerMonths(role) {
			if owner, _ := fragment.Owner(fragment.Row{PickupMonth: month}); owner != role {
				t.Errorf("%s writes month %d, owned by %s", role, month, owner)
			}
		}
	}
	if got := writerMonths(config.RoleCentral); len(got) != 2 {
		t.Errorf("central months %v, want one of each fragment", got)
	}
}

func TestGivenManySequenceNumbers_WhenBuildingPickups_ThenTheyAreUniqueAndValid(t *testing.T) {
	seen := map[string]bool{}
	for sequence := int64(1); sequence <= 5000; sequence++ {
		pickup := uniquePickup(3, sequence)
		if _, err := time.Parse("2006-01-02 15:04:05", pickup); err != nil || seen[pickup] {
			t.Fatalf("sequence %d gave %q (duplicate: %v, parse: %v)", sequence, pickup, seen[pickup], err)
		}
		seen[pickup] = true
	}
}

func TestGivenNoCrashController_WhenRunningTheGlobalCrash_ThenItFailsWithoutWriting(t *testing.T) {
	err := globalCrashCase()(context.Background(), Env{}, newRecorder())
	if err == nil || !strings.Contains(err.Error(), "no crash controller") {
		t.Errorf("got %v, want a crash controller error", err)
	}
}

func TestGivenSeveralRuns_WhenNumberingInserts_ThenTheSequenceIsNeverReset(t *testing.T) {
	start := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	sequence := newSequence(start)
	first := newGlobalCrash(context.Background(), Env{}, newRecorder(), planFor(0), sequence)
	second := newGlobalCrash(context.Background(), Env{}, newRecorder(), planFor(1), sequence)

	firstValue := first.sequence.Add(1)
	secondValue := second.sequence.Add(1)

	if firstValue != start.UnixMilli()+1 || secondValue != firstValue+1 {
		t.Errorf("got %d then %d, want the second run to continue after the first", firstValue, secondValue)
	}
}

func TestGivenALaterProcess_WhenSeedingTheSequence_ThenItStartsAboveTheEarlierOne(t *testing.T) {
	earlier := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	if newSequence(earlier.Add(3*time.Second)).Load() <= newSequence(earlier).Load()+1000 {
		t.Error("a process started later must start well above the earlier sequence")
	}
}

func TestGivenTheMarkerLocation_WhenChoosingIt_ThenItIsAcceptedByTheAPIAndIsNoTaxiZone(t *testing.T) {
	const highestTaxiZone, highestAcceptedLocation = 265, 32767
	if globalMarkerLocation <= highestTaxiZone || globalMarkerLocation > highestAcceptedLocation {
		t.Errorf("marker %d must be above zone %d and at most %d",
			globalMarkerLocation, highestTaxiZone, highestAcceptedLocation)
	}
}

func TestGivenANodeAnsweringWithADeadlock_WhenC3AndAblationWrite_ThenTheyOptOutOfRetryAndCountIt(t *testing.T) {
	var queries []url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query())
		w.WriteHeader(http.StatusConflict)
		w.Write([]byte(`{"error":"deadlock: Error 1213 (40001): Deadlock found when trying to get lock"}`))
	}))
	defer server.Close()
	env := Env{CentralURL: server.URL, Client: harness.NewClient("", time.Second)}

	c3 := newRecorder()
	session := newSession(context.Background(), env, c3, "SERIALIZABLE")
	session.update(config.RoleCentral, 5, 0, firstFare)
	ablationRecorder := newRecorder()
	write := &ablation{
		session: newSession(context.Background(), env, ablationRecorder, "READ COMMITTED"),
		client:  peer.NewClient(config.Config{}),
	}
	write.write(5, map[string]any{"fare_delta": 1})

	if len(queries) != 2 || queries[0].Get("retry") != "false" || queries[1].Get("retry") != "false" {
		t.Fatalf("queries %v, want retry=false on both", queries)
	}
	var c3Result, ablationResult Result
	c3.apply(&c3Result)
	ablationRecorder.apply(&ablationResult)
	if c3Result.Deadlocks != 1 || ablationResult.Deadlocks != 1 {
		t.Errorf("counted %d and %d deadlocks, want 1 and 1", c3Result.Deadlocks, ablationResult.Deadlocks)
	}
}

var (
	oldTrip = harness.Trip{TripID: 1, TaxiType: 1, PULocationID: 100, FareAmount: 10, PickupMonth: 3, Version: 1}
	newTrip = changedBy(oldTrip)
)

func answered(status int, trip *harness.Trip) harness.Response {
	response := harness.Response{StatusCode: status, Body: harness.Body{Trip: trip}}
	if status >= http.StatusBadRequest {
		response.Error = "failed"
	}
	return response
}

func TestGivenReaderAnswers_WhenClassifying_ThenOnlyTheWholeOldOrNewRowCounts(t *testing.T) {
	halfFare, halfLocation := oldTrip, oldTrip
	halfFare.FareAmount, halfLocation.PULocationID = newTrip.FareAmount, newTrip.PULocationID
	cases := []struct {
		name     string
		response harness.Response
		after    *harness.Trip
		want     sight
	}{
		{"old row", answered(200, &oldTrip), &newTrip, sawOld},
		{"new row", answered(200, &newTrip), &newTrip, sawNew},
		{"new fare with old version", answered(200, &halfFare), &newTrip, sawMixed},
		{"new location only", answered(200, &halfLocation), &newTrip, sawMixed},
		{"another row during a delete", answered(200, &newTrip), nil, sawMixed},
		{"clean 404", answered(404, nil), nil, sawNotFound},
		{"server error", answered(500, nil), nil, sawError},
		{"lock timeout", answered(409, nil), &newTrip, sawError},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := classifyRead(testCase.response, oldTrip, testCase.after); got != testCase.want {
				t.Errorf("got %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestGivenWhatAReaderSaw_WhenJudging_ThenTheIsolationLevelDecides(t *testing.T) {
	cases := []struct {
		name     string
		level    string
		deleting bool
		saw      sight
		early    bool
		wantErr  string
	}{
		{"RU may read uncommitted", readUncommitted, false, sawNew, true, ""},
		{"RU may miss an uncommitted delete row", readUncommitted, true, sawNotFound, true, ""},
		{"RC dirty read", readCommitted, false, sawNew, true, "dirty read"},
		{"RR dirty delete", repeatableRead, true, sawNotFound, true, "dirty read"},
		{"SER dirty read", "SERIALIZABLE", false, sawNew, true, "dirty read"},
		{"RC old value", readCommitted, false, sawOld, true, ""},
		{"SER waits then sees the commit", "SERIALIZABLE", false, sawNew, false, ""},
		{"RC must not wait", readCommitted, false, sawNew, false, "waited"},
		{"RR must not wait", repeatableRead, false, sawOld, false, "waited"},
		{"half-applied fails even at RU", readUncommitted, false, sawMixed, true, "half-applied"},
		{"error fails", readUncommitted, true, sawError, true, "an error"},
		{"404 for an update fails", readUncommitted, false, sawNotFound, true, "only updated"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := judgeRead(testCase.level, testCase.deleting, observation{
				role: config.RoleCentral, saw: testCase.saw, beforeCommit: testCase.early,
				response: answered(500, nil),
			})
			switch {
			case testCase.wantErr == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case testCase.wantErr != "" && (err == nil || !strings.Contains(err.Error(), testCase.wantErr)):
				t.Errorf("got %v, want an error containing %q", err, testCase.wantErr)
			}
		})
	}
}

func TestGivenFinalReads_WhenChecking_ThenEveryNodeMustMatchOrAnswerNotFound(t *testing.T) {
	if err := checkFinalRead("x", "frag2", answered(200, &newTrip), &newTrip); err != nil {
		t.Errorf("matching row: %v", err)
	}
	if err := checkFinalRead("x", "frag2", answered(200, &oldTrip), &newTrip); err == nil {
		t.Error("a stale row must fail")
	}
	if err := checkFinalRead("x", "frag2", answered(404, nil), nil); err != nil {
		t.Errorf("deleted row: %v", err)
	}
	if err := checkFinalRead("x", "frag2", answered(500, nil), nil); err == nil {
		t.Error("a 500 after a delete must fail")
	}
}

func TestGivenTheIsolationNames_WhenComparingConstants_ThenC2UsesTheSameSpelling(t *testing.T) {
	want := []string{readUncommitted, readCommitted, repeatableRead, "SERIALIZABLE"}
	if !reflect.DeepEqual(isolationLevels, want) {
		t.Errorf("levels %v, want %v", isolationLevels, want)
	}
}

func repeatObserved(first, second harness.Trip, committed bool) repeatRun {
	return repeatRun{before: oldTrip, after: newTrip, first: first, second: second, committedInBetween: committed}
}

func TestGivenTwoReads_WhenJudging_ThenRepeatableReadAndSerializableNeedThemEqual(t *testing.T) {
	mixed := oldTrip
	mixed.FareAmount = newTrip.FareAmount
	cases := []struct {
		name     string
		level    string
		observed repeatRun
		wantErr  string
	}{
		{"RU may differ", readUncommitted, repeatObserved(oldTrip, newTrip, true), ""},
		{"RC may differ", readCommitted, repeatObserved(oldTrip, newTrip, true), ""},
		{"RC may also be equal", readCommitted, repeatObserved(oldTrip, oldTrip, true), ""},
		{"RR equal", repeatableRead, repeatObserved(oldTrip, oldTrip, true), ""},
		{"RR differ fails", repeatableRead, repeatObserved(oldTrip, newTrip, true), "not repeatable"},
		{"SER equal while the writer waits", serializable, repeatObserved(oldTrip, oldTrip, false), ""},
		{"SER differ fails", serializable, repeatObserved(oldTrip, newTrip, false), "not repeatable"},
		{"RR without a commit in between proves nothing", repeatableRead, repeatObserved(oldTrip, oldTrip, false), "was not tested"},
		{"RC without a commit in between proves nothing", readCommitted, repeatObserved(oldTrip, oldTrip, false), "was not tested"},
		{"first read already changed", readUncommitted, repeatObserved(newTrip, newTrip, true), "first read"},
		{"half-applied second read", readUncommitted, repeatObserved(oldTrip, mixed, true), "half-applied"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := judgeRepeat(testCase.level, testCase.observed)
			switch {
			case testCase.wantErr == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case testCase.wantErr != "" && (err == nil || !strings.Contains(err.Error(), testCase.wantErr)):
				t.Errorf("got %v, want an error containing %q", err, testCase.wantErr)
			}
		})
	}
}

func TestGivenARepeatRun_WhenNoting_ThenBothValuesAndTheWriterWaitAreRecorded(t *testing.T) {
	recorder := newRecorder()
	session := newSession(context.Background(), Env{}, recorder, serializable)
	observed := repeatObserved(oldTrip, oldTrip, false)
	observed.writerTook = 2 * time.Second

	session.noteRepeat(observed)

	var result Result
	recorder.apply(&result)
	notes := strings.Join(result.Notes, "\n")
	for _, want := range []string{"first read: version=1 fare=10.00 location=100", "second read:", "reads are equal",
		"the writer waited (2000 ms)", "committed between the reads: false"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes %q are missing %q", notes, want)
		}
	}
}

func TestGivenTheRepeatCase_WhenCallingTheNode_ThenItAsksForTwoReadsWithoutRetry(t *testing.T) {
	var query url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query()
		w.Write([]byte(`{"reads":[{"trip_id":5,"version":1},{"trip_id":5,"version":2}]}`))
	}))
	defer server.Close()

	response := harness.NewClient("", time.Second).ReadTwice(context.Background(), server.URL, 5, "RR", 100)

	if query.Get("reads") != "2" || query.Get("retry") != "false" || query.Get("hold_ms") != "100" {
		t.Errorf("query %v", query)
	}
	if len(response.Body.Reads) != 2 || response.Body.Reads[1].Version != 2 {
		t.Errorf("reads %+v, want both", response.Body.Reads)
	}
}
