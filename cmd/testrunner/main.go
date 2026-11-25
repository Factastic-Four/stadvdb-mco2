// Command testrunner runs the 12 concurrency cases and 4 failure cases against the
// nodes' JSON API, several times each, and writes timestamped logs to results/.
// All case bodies are stubs for now.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/harness"
)

// Env tells a case where the nodes are.
type Env = harness.Env

// Case is one row of docs/TEST-PLAN.md.
type Case struct {
	ID        string
	Kind      string // "concurrency" | "failure"
	Name      string
	Isolation string // empty for failure cases
	Run       func(ctx context.Context, env Env, rec *Recorder) error
}

// Result is one execution of one case.
type Result struct {
	CaseID         string                   `json:"case_id"`
	Kind           string                   `json:"kind"`
	Name           string                   `json:"name"`
	Isolation      string                   `json:"isolation,omitempty"`
	Run            int                      `json:"run"`
	Started        time.Time                `json:"started"`
	Duration       string                   `json:"duration"`
	Outcome        string                   `json:"outcome"` // PASS | FAIL | NOT_IMPLEMENTED
	Detail         string                   `json:"detail,omitempty"`
	DurationMS     int64                    `json:"duration_ms"`
	Deadlocks      int                      `json:"deadlocks"`
	LockTimeouts   int                      `json:"lock_timeouts"`
	ValuesSeen     []string                 `json:"values_seen"`
	FinalValues    map[string]string        `json:"final_values"`
	VersionsByNode map[string]map[int64]int `json:"versions_by_node"`
	Converged      bool                     `json:"converged"`
	Notes          []string                 `json:"notes"`
}

var errNotImplemented = errors.New("not implemented")

var isolationLevels = db.IsolationNames()

func cases() []Case {
	var all []Case
	scenarios := []struct{ id, name string }{
		{"C1", "concurrent reads"},
		{"C2", "read + write"},
		{"C3", "write + write"},
	}
	for _, level := range isolationLevels {
		for _, sc := range scenarios {
			sc, level := sc, level
			entry := Case{
				ID: fmt.Sprintf("%s-%s", sc.id, shortLevel(level)), Kind: "concurrency",
				Name: sc.name, Isolation: level,
				// TODO: use internal/txn-style API calls to run the scenario at `level`
				// with real overlap, then verify the outcome (values read, final value,
				// lost updates, deadlocks) and return nil only if it matches the expectation
				// documented in docs/TEST-PLAN.md.
				Run: func(ctx context.Context, env Env, rec *Recorder) error {
					return errNotImplemented
				},
			}
			switch sc.id {
			case "C1":
				entry.Run = concurrentReadsCase(level)
			case "C3":
				entry.Run = writeWriteCase(level)
			}
			all = append(all, entry)
		}
	}
	failures := []struct{ id, name string }{
		{"F1", "write to central fails while replicating from Node 2/3"},
		{"F2", "central recovers and applies missed writes"},
		{"F3", "write to Node 2/3 fails while replicating from central"},
		{"F4", "Node 2/3 recovers and applies missed writes"},
		{"F5", "node stops right after a commit"},
		{"F6", "the same change is delivered twice"},
		{"F7", "the receiver cannot apply while a row is locked"},
		{"F8", "central down: write forwarded to the owner"},
	}
	for _, f := range failures {
		all = append(all, Case{
			ID: f.id, Kind: "failure", Name: f.name,
			Run: failureCase(f.id),
		})
	}
	all = append(all, Case{
		ID: "F9", Kind: "failure", Name: "global crash: all nodes stop and restart",
		Run: countingConflicts(globalCrashCase()),
	})
	return append(all, ablationCases()...)
}

func shortLevel(level string) string {
	return map[string]string{
		"READ UNCOMMITTED": "RU", "READ COMMITTED": "RC",
		"REPEATABLE READ": "RR", "SERIALIZABLE": "SER",
	}[level]
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
