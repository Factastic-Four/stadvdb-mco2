package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"stadvdb-mco2/internal/caserun"
	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/peer"
)

const (
	pendingCasePrefix = "C2-"
	pendingCaseNote   = "pending #11"
	internalCasePath  = "/internal/case-run"
	runCasePathPrefix = "/admin/run-case/"
	eventSlack        = 2 * time.Second
)

// caseHost starts cases and reports the latest run. Central runs them itself; the other
// nodes forward to Central, so every page shows the same run.
type caseHost interface {
	Start(ctx context.Context, id string) (caserun.Run, error)
	Current(ctx context.Context) (caserun.Run, error)
}

type localCases struct{ manager *caserun.Manager }

func (host localCases) Start(_ context.Context, id string) (caserun.Run, error) {
	return host.manager.Start(id)
}

func (host localCases) Current(context.Context) (caserun.Run, error) {
	return host.manager.Current(), nil
}

type centralCases struct{ peers *peer.Client }

func (host centralCases) Start(ctx context.Context, id string) (caserun.Run, error) {
	var run caserun.Run
	err := host.peers.Do(ctx, config.RoleCentral, http.MethodPost, runCasePathPrefix+id, nil, &run)
	return run, err
}

func (host centralCases) Current(ctx context.Context) (caserun.Run, error) {
	var run caserun.Run
	err := host.peers.Do(ctx, config.RoleCentral, http.MethodGet, internalCasePath, nil, &run)
	return run, err
}

func (s *Server) defaultCases() caseHost {
	if s.cfg.Role != config.RoleCentral {
		return centralCases{peer.NewClient(s.cfg)}
	}
	options := caserun.Options{
		CentralURL: s.cfg.PeerCentralURL,
		Frag2URL:   s.cfg.PeerFrag2URL,
		Frag3URL:   s.cfg.PeerFrag3URL,
		Restore:    s.restoreAllNodes,
	}
	return localCases{caserun.NewManager(options, func() context.Context { return s.ctx })}
}

// WithCases replaces how cases are started and read.
func (s *Server) WithCases(cases caseHost) *Server {
	s.cases = cases
	return s
}

func (s *Server) restoreAllNodes(ctx context.Context) error {
	var failures []error
	for _, role := range clusterRoles {
		if err := s.peers.SetDown(ctx, role, false); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", role, err))
		}
	}
	return errors.Join(failures...)
}

func isPendingCase(id string) bool {
	return strings.HasPrefix(id, pendingCasePrefix)
}

func (s *Server) runCase(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isCaseID(id) {
		writeError(w, http.StatusNotFound, "unknown case id")
		return
	}
	if isPendingCase(id) {
		writeError(w, http.StatusNotImplemented, id+" is "+pendingCaseNote)
		return
	}
	run, err := s.cases.Start(r.Context(), id)
	if err != nil {
		writeError(w, caseErrorStatus(err), caseErrorMessage(err))
		return
	}
	s.events.Addf(eventlog.KindNode, "case %s is running", id)
	writeJSON(w, http.StatusAccepted, run)
}

// caseErrorStatus keeps Central's status when the error came back from a forwarded call.
func caseErrorStatus(err error) int {
	if status := peer.StatusCode(err); status != 0 {
		return status
	}
	switch {
	case errors.Is(err, caserun.ErrBusy):
		return http.StatusConflict
	case errors.Is(err, caserun.ErrMissingSetting):
		return http.StatusPreconditionFailed
	case errors.Is(err, caserun.ErrNoRunner):
		return http.StatusNotImplemented
	}
	return http.StatusServiceUnavailable
}

func caseErrorMessage(err error) string {
	var peerErr *peer.Error
	if errors.As(err, &peerErr) && peerErr.Status != 0 {
		return peerErr.Message
	}
	return err.Error()
}

func (s *Server) internalCaseRun(w http.ResponseWriter, r *http.Request) {
	run, err := s.cases.Current(r.Context())
	if err != nil {
		writeError(w, caseErrorStatus(err), caseErrorMessage(err))
		return
	}
	writeJSON(w, http.StatusOK, run)
}

type caseRunView struct {
	Run      caserun.Run
	Problem  string
	Events   []eventlog.Event
	Problems []string
}

func (s *Server) caseRunFragment(w http.ResponseWriter, r *http.Request) {
	run, err := s.cases.Current(r.Context())
	if err != nil {
		s.render(w, "case-run", caseRunView{Problem: "cannot read the run from Central: " + err.Error()})
		return
	}
	view := caseRunView{Run: run}
	if run.ID != "" {
		events, problems := s.collectEvents(r.Context())
		view.Events, view.Problems = eventsDuring(events, run), problems
	}
	s.render(w, "case-run", view)
}

// eventsDuring keeps the events logged while the run was active, oldest first.
func eventsDuring(events []eventlog.Event, run caserun.Run) []eventlog.Event {
	from := run.Started.Add(-eventSlack)
	until := run.Finished.Add(eventSlack)
	var during []eventlog.Event
	for _, event := range events {
		afterRun := !run.Finished.IsZero() && event.Time.After(until)
		if !event.Time.Before(from) && !afterRun {
			during = append(during, event)
		}
	}
	slices.Reverse(during)
	return during
}
