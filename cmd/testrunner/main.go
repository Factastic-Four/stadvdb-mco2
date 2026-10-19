// Command testrunner runs the 12 concurrency cases and 4 failure cases against the
// nodes' JSON API, several times each, and writes timestamped logs to results/.
// All case bodies are stubs for now.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
)

// Env tells a case where the nodes are.
type Env struct {
	CentralURL, Frag2URL, Frag3URL string
}

// Case is one row of docs/TEST-PLAN.md.
type Case struct {
	ID        string
	Kind      string // "concurrency" | "failure"
	Name      string
	Isolation string // empty for failure cases
	Run       func(ctx context.Context, env Env) error
}

// Result is one execution of one case.
type Result struct {
	CaseID    string    `json:"case_id"`
	Kind      string    `json:"kind"`
	Name      string    `json:"name"`
	Isolation string    `json:"isolation,omitempty"`
	Run       int       `json:"run"`
	Started   time.Time `json:"started"`
	Duration  string    `json:"duration"`
	Outcome   string    `json:"outcome"` // PASS | FAIL | NOT_IMPLEMENTED
	Detail    string    `json:"detail,omitempty"`
}

var errNotImplemented = errors.New("not implemented")

var isolationLevels = []string{"READ UNCOMMITTED", "READ COMMITTED", "REPEATABLE READ", "SERIALIZABLE"}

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
			all = append(all, Case{
				ID: fmt.Sprintf("%s-%s", sc.id, shortLevel(level)), Kind: "concurrency",
				Name: sc.name, Isolation: level,
				// TODO: use internal/txn-style API calls to run the scenario at `level`
				// with real overlap, then verify the outcome (values read, final value,
				// lost updates, deadlocks) and return nil only if it matches the expectation
				// documented in docs/TEST-PLAN.md.
				Run: func(ctx context.Context, env Env) error { return errNotImplemented },
			})
		}
	}
	failures := []struct{ id, name string }{
		{"F1", "write to central fails while replicating from Node 2/3"},
		{"F2", "central recovers and applies missed writes"},
		{"F3", "write to Node 2/3 fails while replicating from central"},
		{"F4", "Node 2/3 recovers and applies missed writes"},
	}
	for _, f := range failures {
		all = append(all, Case{
			ID: f.id, Kind: "failure", Name: f.name,
			// TODO: use POST /admin/down and /admin/up plus the update API to create the
			// failure, then check pending outbox counts and, after recovery, that all
			// nodes converge to the same data.
			Run: func(ctx context.Context, env Env) error { return errNotImplemented },
		})
	}
	return all
}

func shortLevel(level string) string {
	return map[string]string{"READ UNCOMMITTED": "RU", "READ COMMITTED": "RC", "REPEATABLE READ": "RR", "SERIALIZABLE": "SER"}[level]
}

func main() {
	env := Env{}
	flag.StringVar(&env.CentralURL, "central", getenv("CENTRAL_URL", "http://127.0.0.1:8081"), "central node URL")
	flag.StringVar(&env.Frag2URL, "frag2", getenv("FRAG2_URL", "http://127.0.0.1:8082"), "frag2 node URL")
	flag.StringVar(&env.Frag3URL, "frag3", getenv("FRAG3_URL", "http://127.0.0.1:8083"), "frag3 node URL")
	runs := flag.Int("runs", 3, "runs per case")
	outDir := flag.String("out", "results", "directory for log files")
	flag.Parse()

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		log.Fatal(err)
	}
	stamp := time.Now().Format("20060102-150405")
	textFile, err := os.Create(filepath.Join(*outDir, stamp+".log"))
	if err != nil {
		log.Fatal(err)
	}
	defer textFile.Close()

	var results []Result
	for _, c := range cases() {
		for run := 1; run <= *runs; run++ {
			res := Result{CaseID: c.ID, Kind: c.Kind, Name: c.Name, Isolation: c.Isolation, Run: run, Started: time.Now()}
			err := c.Run(context.Background(), env)
			res.Duration = time.Since(res.Started).String()
			switch {
			case err == nil:
				res.Outcome = "PASS"
			case errors.Is(err, errNotImplemented):
				res.Outcome, res.Detail = "NOT_IMPLEMENTED", "not implemented"
			default:
				res.Outcome, res.Detail = "FAIL", err.Error()
			}
			line := fmt.Sprintf("%s %-12s %-20s run=%d %s %s", res.Started.Format(time.RFC3339), c.ID, c.Isolation, run, res.Outcome, res.Detail)
			fmt.Println(line)
			fmt.Fprintln(textFile, line)
			results = append(results, res)
		}
	}

	jsonBytes, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(*outDir, stamp+".json"), jsonBytes, 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("wrote %s/%s.{log,json}\n", *outDir, stamp)
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
