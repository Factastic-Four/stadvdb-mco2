// Package caserun runs one testrunner case at a time as a child process and keeps its result.
package caserun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// State is where a run stands.
type State string

const (
	Running  State = "RUNNING"
	Passed   State = "PASS"
	Failed   State = "FAIL"
	TimedOut State = "TIMED OUT"
	Errored  State = "ERROR"
)

const (
	DefaultBinary  = "testrunner"
	DefaultTimeout = 3 * time.Minute
	DefaultGrace   = 45 * time.Second

	cleanupTimeout  = time.Minute
	keptOutputLines = 40
	timeFormat      = "15:04:05"
)

var (
	databaseCases = []string{"F5", "F6", "F7", "F8", "F9"}
	databaseKeys  = []string{"CENTRAL_DSN", "FRAG2_DSN", "FRAG3_DSN"}
)

var (
	// ErrBusy means another case is still running.
	ErrBusy = errors.New("a case is already running")
	// ErrMissingSetting means the node is not configured to run the case.
	ErrMissingSetting = errors.New("missing setting")
	// ErrNoRunner means the testrunner binary is not installed on this node.
	ErrNoRunner = errors.New("testrunner binary not found")
)

// Run is one execution of one case. The zero value means nothing has run yet.
type Run struct {
	ID       string    `json:"id,omitempty"`
	State    State     `json:"state,omitempty"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	Detail   string    `json:"detail,omitempty"`
	Notes    []string  `json:"notes,omitempty"`
	Output   []string  `json:"output,omitempty"`
}

// Options says how to start the runner. Restore brings every node back up after a run
// that was cut off, because a killed runner may leave nodes flagged down.
type Options struct {
	Binary     string
	CentralURL string
	Frag2URL   string
	Frag3URL   string
	Timeout    time.Duration
	Grace      time.Duration
	Lookup     func(name string) string
	Restore    func(ctx context.Context) error
}

// Manager allows only one run at a time and remembers the latest one.
type Manager struct {
	options Options
	base    func() context.Context

	mutex   sync.Mutex
	current Run
	workers sync.WaitGroup
}

// NewManager returns a manager whose runs are cancelled when the base context is.
func NewManager(options Options, base func() context.Context) *Manager {
	if options.Binary == "" {
		options.Binary = DefaultBinary
	}
	if options.Timeout <= 0 {
		options.Timeout = DefaultTimeout
	}
	if options.Grace <= 0 {
		options.Grace = DefaultGrace
	}
	if options.Lookup == nil {
		options.Lookup = os.Getenv
	}
	if base == nil {
		base = context.Background
	}
	return &Manager{options: options, base: base}
}

// DatabaseCases lists the cases that read the nodes' databases directly.
func DatabaseCases() []string {
	return slices.Clone(databaseCases)
}

// NeedsDatabase reports whether a case reads the nodes' databases directly.
func NeedsDatabase(id string) bool {
	return slices.Contains(databaseCases, id)
}

// Current returns the latest run.
func (manager *Manager) Current() Run {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()
	return manager.current
}

// Wait blocks until the runs started so far have finished.
func (manager *Manager) Wait() {
	manager.workers.Wait()
}

// Start begins a run of the case and returns at once.
func (manager *Manager) Start(id string) (Run, error) {
	if err := manager.checkSettings(id); err != nil {
		return Run{}, err
	}
	binary, err := exec.LookPath(manager.options.Binary)
	if err != nil {
		return Run{}, fmt.Errorf("%w: %q is not installed on this node", ErrNoRunner, manager.options.Binary)
	}

	manager.mutex.Lock()
	defer manager.mutex.Unlock()
	if manager.current.State == Running {
		return Run{}, fmt.Errorf("%w: %s (started %s); wait for it to finish",
			ErrBusy, manager.current.ID, manager.current.Started.Format(timeFormat))
	}
	manager.current = Run{ID: id, State: Running, Started: time.Now()}
	manager.workers.Add(1)
	go manager.execute(binary, manager.current)
	return manager.current, nil
}

func (manager *Manager) checkSettings(id string) error {
	urls := map[string]string{
		"PEER_CENTRAL_URL": manager.options.CentralURL,
		"PEER_FRAG2_URL":   manager.options.Frag2URL,
		"PEER_FRAG3_URL":   manager.options.Frag3URL,
	}
	var missing []string
	for name, value := range urls {
		if value == "" {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		return fmt.Errorf("%w: set %s on this node", ErrMissingSetting, strings.Join(missing, ", "))
	}
	if !NeedsDatabase(id) {
		return nil
	}
	for _, name := range databaseKeys {
		if manager.options.Lookup(name) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %s needs direct database access; set %s on this node",
			ErrMissingSetting, id, strings.Join(missing, ", "))
	}
	return nil
}

func (manager *Manager) execute(binary string, run Run) {
	defer manager.workers.Done()
	ctx, cancel := context.WithTimeout(manager.base(), manager.options.Timeout)
	defer cancel()

	finished := manager.perform(ctx, binary, run)
	if finished.State == TimedOut || finished.State == Errored {
		finished.Notes = append(finished.Notes, manager.restoreNodes())
	}
	finished.Finished = time.Now()

	manager.mutex.Lock()
	defer manager.mutex.Unlock()
	manager.current = finished
}

func (manager *Manager) perform(ctx context.Context, binary string, run Run) Run {
	directory, err := os.MkdirTemp("", "caserun-*")
	if err != nil {
		run.State, run.Detail = Errored, err.Error()
		return run
	}
	defer os.RemoveAll(directory)

	output, runErr := manager.command(ctx, binary, run.ID, directory).CombinedOutput()
	run.Output = lastLines(string(output), keptOutputLines)
	return judge(ctx, run, directory, runErr, manager.options.Timeout)
}

// command interrupts the runner first, so its own cleanup can bring the nodes back,
// and kills it only after the grace period.
func (manager *Manager) command(ctx context.Context, binary, id, directory string) *exec.Cmd {
	command := exec.CommandContext(ctx, binary,
		"-only", id, "-runs", "1", "-crash-mode", "flag", "-out", directory,
		"-central", manager.options.CentralURL,
		"-frag2", manager.options.Frag2URL,
		"-frag3", manager.options.Frag3URL)
	command.Cancel = func() error { return command.Process.Signal(os.Interrupt) }
	command.WaitDelay = manager.options.Grace
	return command
}

type result struct {
	Outcome string   `json:"outcome"`
	Detail  string   `json:"detail"`
	Notes   []string `json:"notes"`
}

func judge(ctx context.Context, run Run, directory string, runErr error, limit time.Duration) Run {
	recorded, readErr := readResult(directory)
	run.Notes = recorded.Notes
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		run.State, run.Detail = TimedOut, fmt.Sprintf("timed out after %s", limit)
	case ctx.Err() != nil:
		run.State, run.Detail = Errored, "the node stopped the run: "+ctx.Err().Error()
	case runErr != nil:
		run.State, run.Detail = Errored, "the runner failed: "+runErr.Error()
	case readErr != nil:
		run.State, run.Detail = Errored, readErr.Error()
	case recorded.Outcome == string(Passed):
		run.State = Passed
	default:
		run.State, run.Detail = Failed, recorded.Detail
	}
	return run
}

func readResult(directory string) (result, error) {
	files, err := filepath.Glob(filepath.Join(directory, "*.json"))
	if err != nil || len(files) == 0 {
		return result{}, errors.Join(err, errors.New("the runner wrote no result"))
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		return result{}, fmt.Errorf("read the result: %w", err)
	}
	var results []result
	if err := json.Unmarshal(raw, &results); err != nil {
		return result{}, fmt.Errorf("decode the result: %w", err)
	}
	if len(results) == 0 {
		return result{}, errors.New("the runner ran no case")
	}
	return results[len(results)-1], nil
}

func (manager *Manager) restoreNodes() string {
	if manager.options.Restore == nil {
		return "the nodes were not restored automatically: check that every node is UP"
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	if err := manager.options.Restore(ctx); err != nil {
		return "could not bring every node back up: " + err.Error()
	}
	return "asked every node to come back up"
}

func lastLines(text string, limit int) []string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	lines := strings.Split(trimmed, "\n")
	return lines[max(0, len(lines)-limit):]
}
