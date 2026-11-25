package caserun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const findArguments = `#!/bin/sh
arguments="$*"
while [ $# -gt 0 ]; do
  [ "$1" = "-out" ] && out=$2
  shift
done
`

func fakeRunner(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "testrunner")
	if err := os.WriteFile(path, []byte(findArguments+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func options(binary string) Options {
	return Options{
		Binary: binary, CentralURL: "http://c", Frag2URL: "http://2", Frag3URL: "http://3",
		Lookup: func(string) string { return "dsn" },
	}
}

func finishedRun(t *testing.T, manager *Manager, id string) Run {
	t.Helper()
	if _, err := manager.Start(id); err != nil {
		t.Fatalf("start %s: %v", id, err)
	}
	manager.Wait()
	return manager.Current()
}

func TestGivenAPassingRunner_WhenRun_ThenStatePassWithNotesAndOutput(t *testing.T) {
	binary := fakeRunner(t, `echo "ran $arguments"
echo '[{"outcome":"PASS","notes":["step one"]}]' > "$out/result.json"`)

	run := finishedRun(t, NewManager(options(binary), nil), "F1")

	if run.State != Passed || len(run.Notes) != 1 || run.Finished.IsZero() {
		t.Fatalf("got %+v, want PASS with one note and a finish time", run)
	}
	line := strings.Join(run.Output, "\n")
	for _, want := range []string{"-only F1", "-runs 1", "-crash-mode flag", "-central http://c", "-frag3 http://3"} {
		if !strings.Contains(line, want) {
			t.Errorf("arguments %q are missing %q", line, want)
		}
	}
}

func TestGivenAFailingCase_WhenRun_ThenStateFailWithTheRunnersDetail(t *testing.T) {
	binary := fakeRunner(t, `echo '[{"outcome":"FAIL","detail":"copies differ"}]' > "$out/result.json"`)

	run := finishedRun(t, NewManager(options(binary), nil), "C1-RU")

	if run.State != Failed || run.Detail != "copies differ" {
		t.Errorf("got %+v, want FAIL with the detail", run)
	}
}

func TestGivenARunnerThatWritesNothing_WhenRun_ThenStateError(t *testing.T) {
	run := finishedRun(t, NewManager(options(fakeRunner(t, "exit 0")), nil), "F1")
	if run.State != Errored || !strings.Contains(run.Detail, "no result") {
		t.Errorf("got %+v, want ERROR about the missing result", run)
	}
}

func TestGivenARunnerThatExitsWithAnError_WhenRun_ThenStateErrorAndTheOutputIsKept(t *testing.T) {
	run := finishedRun(t, NewManager(options(fakeRunner(t, "echo boom; exit 2")), nil), "F1")
	if run.State != Errored || len(run.Output) != 1 || run.Output[0] != "boom" {
		t.Errorf("got %+v, want ERROR with the output", run)
	}
}

func TestGivenASlowRunner_WhenTheLimitPasses_ThenTimedOutAndTheNodesAreRestored(t *testing.T) {
	var restores atomic.Int32
	settings := options(fakeRunner(t, "exec sleep 30"))
	settings.Timeout, settings.Grace = 200*time.Millisecond, 200*time.Millisecond
	settings.Restore = func(context.Context) error {
		restores.Add(1)
		return nil
	}
	started := time.Now()

	run := finishedRun(t, NewManager(settings, nil), "F3")

	if run.State != TimedOut || !strings.Contains(run.Detail, "timed out") {
		t.Errorf("got %+v, want TIMED OUT", run)
	}
	if restores.Load() != 1 || time.Since(started) > 5*time.Second {
		t.Errorf("restores=%d after %v, want one restore quickly", restores.Load(), time.Since(started))
	}
}

func TestGivenARunIsActive_WhenStartingAnother_ThenBusyUntilItFinishes(t *testing.T) {
	binary := fakeRunner(t, `sleep 0.4
echo '[{"outcome":"PASS"}]' > "$out/result.json"`)
	manager := NewManager(options(binary), nil)
	if _, err := manager.Start("F1"); err != nil {
		t.Fatal(err)
	}

	_, err := manager.Start("F3")

	if !errors.Is(err, ErrBusy) || !strings.Contains(err.Error(), "F1") {
		t.Errorf("got %v, want busy naming F1", err)
	}
	manager.Wait()
	if _, err := manager.Start("F3"); err != nil {
		t.Errorf("after the first run finished: %v", err)
	}
	manager.Wait()
}

func TestGivenNoDatabaseSettings_WhenStarting_ThenOnlyDatabaseCasesAreRefused(t *testing.T) {
	settings := options(fakeRunner(t, `echo '[{"outcome":"PASS"}]' > "$out/result.json"`))
	settings.Lookup = func(name string) string {
		if name == "CENTRAL_DSN" {
			return "dsn"
		}
		return ""
	}
	manager := NewManager(settings, nil)

	for _, id := range DatabaseCases() {
		_, err := manager.Start(id)
		if !errors.Is(err, ErrMissingSetting) || !strings.Contains(err.Error(), "FRAG2_DSN, FRAG3_DSN") {
			t.Errorf("%s: got %v, want the two missing names", id, err)
		}
	}
	if run := finishedRun(t, manager, "F1"); run.State != Passed {
		t.Errorf("F1 needs no database setting, got %+v", run)
	}
}

func TestGivenNoPeerURL_WhenStarting_ThenTheSettingIsNamed(t *testing.T) {
	settings := options("true")
	settings.Frag3URL = ""
	_, err := NewManager(settings, nil).Start("F1")
	if !errors.Is(err, ErrMissingSetting) || !strings.Contains(err.Error(), "PEER_FRAG3_URL") {
		t.Errorf("got %v, want PEER_FRAG3_URL named", err)
	}
}

func TestGivenNoRunnerBinary_WhenStarting_ThenAClearErrorAndNothingIsRunning(t *testing.T) {
	manager := NewManager(options("no-such-testrunner-binary"), nil)
	_, err := manager.Start("F1")
	if !errors.Is(err, ErrNoRunner) || manager.Current().State != "" {
		t.Errorf("got %v with state %q, want ErrNoRunner and nothing running", err, manager.Current().State)
	}
}

func TestGivenLongOutput_WhenKeepingIt_ThenOnlyTheLastLinesRemain(t *testing.T) {
	if got := lastLines("a\nb\nc\n", 2); len(got) != 2 || got[0] != "b" || got[1] != "c" {
		t.Errorf("got %v", got)
	}
	if got := lastLines("  \n", 2); got != nil {
		t.Errorf("blank output gave %v", got)
	}
}
