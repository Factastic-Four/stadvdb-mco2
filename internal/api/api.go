// Package api serves the htmx pages and the JSON endpoints used by testrunner.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/peer"
	"stadvdb-mco2/internal/recovery"
	"stadvdb-mco2/internal/replication"
	"stadvdb-mco2/internal/status"
	"stadvdb-mco2/internal/web"
)

type Server struct {
	ctx    context.Context
	cfg    config.Config
	db     *sql.DB
	tmpl   *template.Template
	down   atomic.Bool // simulated crash flag, toggled by /admin/down and /admin/up
	recvr  *replication.Receiver
	events *eventlog.Log
	store  Store
	lister Lister
	peers  Peers
	cases  caseHost
	// recoveries tracks the recovery runs started by /admin/up.
	recoveries sync.WaitGroup
}

const logPanelSize = 50

func New(cfg config.Config, d *sql.DB, tmpl *template.Template, events *eventlog.Log) *Server {
	recvr := &replication.Receiver{DB: d, Role: cfg.Role, Events: events}
	server := &Server{
		ctx:    context.Background(),
		cfg:    cfg,
		db:     d,
		tmpl:   tmpl,
		recvr:  recvr,
		events: events,
		store:  txnStore{db: d},
		lister: dbLister{db: d},
		peers:  peer.NewClient(cfg),
	}
	server.cases = server.defaultCases()
	return server
}

func (s *Server) WithContext(ctx context.Context) *Server {
	if ctx != nil {
		s.ctx = ctx
	}

	return s
}

// Down reports whether the node is in simulated-crash mode.
func (s *Server) Down() bool {
	return s.down.Load()
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(web.Static())))
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /api/status", s.apiStatus)
	mux.HandleFunc("GET /api/verify", s.apiVerify)
	mux.HandleFunc("GET /fragments/status", s.statusFragment)
	mux.HandleFunc("GET /fragments/log", s.logFragment)
	mux.HandleFunc("GET /fragments/trips", s.tripsFragment)
	mux.HandleFunc("GET /fragments/cluster", s.clusterFragment)
	mux.HandleFunc("GET /fragments/cluster-log", s.clusterLogFragment)
	mux.HandleFunc("GET /fragments/conflicts", s.conflictsFragment)
	mux.HandleFunc("POST /admin/cluster/{role}/{action}", s.adminCluster)
	mux.HandleFunc("GET /internal/events", s.internalEvents)
	mux.HandleFunc("GET /internal/trips/{id}", s.internalTrip)
	mux.HandleFunc("GET /internal/state", s.internalState)
	mux.HandleFunc("POST /internal/flush", s.internalFlush)
	mux.HandleFunc("GET /cluster", s.cluster)
	mux.HandleFunc("POST /admin/run-case/{id}", s.runCase)
	mux.HandleFunc("GET /internal/case-run", s.internalCaseRun)
	mux.HandleFunc("GET /fragments/case-run", s.caseRunFragment)
	mux.HandleFunc("POST /admin/down", s.adminSetDown(true))
	mux.HandleFunc("POST /admin/up", s.adminSetDown(false))
	mux.HandleFunc("POST /api/trips", s.tripInsert)
	mux.HandleFunc("POST /api/trips/{id}/read", s.tripRead)
	mux.HandleFunc("POST /api/trips/{id}/update", s.tripUpdate)
	mux.HandleFunc("POST /api/trips/{id}/delete", s.tripDelete)
	mux.Handle("POST /internal/replicate", s.recvr)
	return s.requireSecret(s.simulatedCrash(mux))
}

// simulatedCrash answers 503 to everything that would touch the database or a
// peer while the crash flag is set. Only the pages and endpoints needed to
// observe the node and bring it back stay reachable. /healthz stays up on
// purpose: it is the container healthcheck and only reports process liveness.
func (s *Server) simulatedCrash(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Down() && !crashExempt(r.URL.Path) {
			writeJSON(
				w,
				http.StatusServiceUnavailable,
				map[string]string{
					"error": "node is down (simulated crash)",
				},
			)

			return
		}

		next.ServeHTTP(w, r)
	})
}

var (
	exemptPaths = []string{
		"/",
		"/cluster",
		"/healthz",
		"/internal/events",
		"/internal/case-run",
		"/api/status",
	}
	exemptPrefixes = []string{
		"/admin/",
		"/static/",
		"/fragments/",
	}
)

func crashExempt(path string) bool {
	return slices.Contains(exemptPaths, path) ||
		slices.ContainsFunc(exemptPrefixes, func(prefix string) bool {
			return strings.HasPrefix(path, prefix)
		})
}

func (s *Server) status(ctx context.Context) status.Status {
	st := status.Status{
		Role: s.cfg.Role, NodeID: s.cfg.NodeID, Up: !s.Down(),
		DefaultIsolation: s.cfg.DefaultIsolation,
	}

	if !st.Up {
		return st // while "crashed" we do not touch the database
	}

	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// COUNT(*) is a full index scan; fine for a few hundred thousand rows.
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM trips WHERE deleted = 0`).Scan(&st.RowCount); err != nil {
		log.Printf("status: row count unavailable, COUNT(*) failed after %s: %v",
			time.Since(started).Round(time.Millisecond), err)
		st.Error = err.Error()
		return st
	}

	pending, err := replication.PendingCount(ctx, s.db)
	if err != nil {
		st.Error = err.Error()
		return st
	}

	st.PendingOutbox = pending
	st.DBOK = true

	return st
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	page := s.basePage("index", presentRequested(r))
	page["Status"] = s.status(r.Context())
	page["Isolation"] = s.isolationChoices()
	page["CaseGroups"] = caseGroups()
	page["TripsURL"] = tripsURL("", 0)
	s.render(w, "base", page)
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	w.Write([]byte("ok\n"))
}

func (s *Server) apiStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.status(r.Context()))
}

func (s *Server) apiVerify(w http.ResponseWriter, r *http.Request) {
	report := recovery.Verify(r.Context(), peer.NewClient(s.cfg))
	code := http.StatusOK
	if !report.Converged {
		code = http.StatusConflict
	}

	writeJSON(w, code, report)
}

func (s *Server) internalState(w http.ResponseWriter, r *http.Request) {
	state, err := recovery.InspectState(r.Context(), s.db, s.cfg.Role)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, state)
}

func (s *Server) internalFlush(w http.ResponseWriter, r *http.Request) {
	target := r.URL.Query().Get("target")
	replication.FlushTarget(target)
	writeJSON(w, http.StatusOK, map[string]any{"flushed": true, "target": target})
}

func (s *Server) statusFragment(w http.ResponseWriter, r *http.Request) {
	s.render(w, "status", s.status(r.Context()))
}

func (s *Server) logFragment(w http.ResponseWriter, r *http.Request) {
	s.render(w, "log", s.events.Recent(logPanelSize))
}

func downMessage(down bool) string {
	if down {
		return "node is DOWN (simulated crash)"
	}

	return "node is UP again"
}

// adminSetDown flips the simulated crash flag. htmx callers get the refreshed
// status fragment, other callers get JSON.
func (s *Server) adminSetDown(down bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.down.Store(down)
		s.events.Add(eventlog.KindNode, downMessage(down))

		if !down {
			s.recoveries.Go(s.runRecovery)
		}
		if r.Header.Get("HX-Request") != "" {
			s.render(w, "status", s.status(r.Context()))
			return
		}

		writeJSON(w, http.StatusOK, map[string]bool{"down": down})
	}
}

func (s *Server) runRecovery() {
	base := s.ctx
	if base == nil {
		base = context.Background()
	}

	recovery.Recover(base, s.cfg, peer.NewClient(s.cfg), s.events)
}

func (s *Server) render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, name, data); err != nil {
		log.Printf("render %s: %v", name, err)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
