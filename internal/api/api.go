// Package api serves the htmx pages and the JSON endpoints used by testrunner.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/replication"
	"stadvdb-mco2/internal/web"
)

type Server struct {
	cfg   config.Config
	db    *sql.DB
	tmpl  *template.Template
	down  atomic.Bool // simulated crash flag, toggled by /admin/down and /admin/up
	recvr *replication.Receiver
}

func New(cfg config.Config, d *sql.DB, tmpl *template.Template) *Server {
	return &Server{cfg: cfg, db: d, tmpl: tmpl, recvr: &replication.Receiver{DB: d}}
}

// Down reports whether the node is in simulated-crash mode.
func (s *Server) Down() bool { return s.down.Load() }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(web.Static())))
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /api/status", s.apiStatus)
	mux.HandleFunc("GET /fragments/status", s.statusFragment)
	mux.HandleFunc("GET /fragments/log", s.logFragment)
	mux.HandleFunc("POST /admin/down", s.adminSetDown(true))
	mux.HandleFunc("POST /admin/up", s.adminSetDown(false))

	mux.HandleFunc("POST /api/trips/{id}/read", s.tripRead)
	mux.HandleFunc("POST /api/trips/{id}/update", s.tripUpdate)
	mux.HandleFunc("POST /api/trips/{id}/delete", s.tripDelete)
	mux.Handle("POST /internal/replicate", s.recvr)
	return s.simulatedCrash(mux)
}

// simulatedCrash answers 503 to everything that would touch the database or a
// peer while the crash flag is set. Only the pages and endpoints needed to
// observe the node and bring it back stay reachable. /healthz stays up on
// purpose: it is the container healthcheck and only reports process liveness.
func (s *Server) simulatedCrash(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Down() && !crashExempt(r.URL.Path) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "node is down (simulated crash)"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func crashExempt(path string) bool {
	return path == "/" || path == "/healthz" || path == "/api/status" ||
		strings.HasPrefix(path, "/admin/") || strings.HasPrefix(path, "/static/") ||
		strings.HasPrefix(path, "/fragments/")
}

type Status struct {
	Role          string `json:"role"`
	NodeID        string `json:"node_id"`
	Up            bool   `json:"up"`
	DBOK          bool   `json:"db_ok"`
	RowCount      int64  `json:"row_count"`
	PendingOutbox int64  `json:"pending_outbox"`
	Error         string `json:"error,omitempty"`
}

func (s *Server) status(ctx context.Context) Status {
	st := Status{Role: s.cfg.Role, NodeID: s.cfg.NodeID, Up: !s.Down()}
	if !st.Up {
		return st // while "crashed" we do not touch the database
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// COUNT(*) is a full index scan; fine for a few hundred thousand rows.
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM trips`).Scan(&st.RowCount); err != nil {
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
	st := s.status(r.Context())
	s.render(w, "base", map[string]any{"NodeID": s.cfg.NodeID, "Role": s.cfg.Role, "Status": st})
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	w.Write([]byte("ok\n"))
}

func (s *Server) apiStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.status(r.Context()))
}

func (s *Server) statusFragment(w http.ResponseWriter, r *http.Request) {
	s.render(w, "status", s.status(r.Context()))
}

// logFragment is the auto-refreshing log panel.
// TODO: show the most recent replication_log entries and recovery events of this node.
func (s *Server) logFragment(w http.ResponseWriter, r *http.Request) {
	s.render(w, "log", "(log panel placeholder: no events recorded yet)")
}

// adminSetDown flips the simulated crash flag. htmx callers get the refreshed
// status fragment, other callers get JSON.
//
// TODO: on recover (down=false) also start the recovery procedure
// (internal/recovery.Recover).
func (s *Server) adminSetDown(down bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.down.Store(down)
		log.Printf("simulated crash flag set: down=%v", down)
		if r.Header.Get("HX-Request") != "" {
			s.render(w, "status", s.status(r.Context()))
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"down": down})
	}
}

// tripRead must read one trip at the isolation level given in the JSON body
// ({"isolation": "REPEATABLE READ", "hold_ms": 0}) and return the row and its version.
// TODO: call txn.Read; return 404 when the row does not exist on this node.
func (s *Server) tripRead(w http.ResponseWriter, r *http.Request) { notImplemented(w) }

// tripUpdate must update fields of one trip ({"isolation": ..., "hold_ms": ...,
// "fields": {"fare_amount": 12.5}}), bump version, write the replication_log
// entries in the same transaction, and return the new version.
// TODO: call txn.Update; return 409 on deadlock/serialization failure so tests can count it.
func (s *Server) tripUpdate(w http.ResponseWriter, r *http.Request) { notImplemented(w) }

// tripDelete must delete one trip and queue the delete for replication in the same transaction.
// TODO: call txn.Delete.
func (s *Server) tripDelete(w http.ResponseWriter, r *http.Request) { notImplemented(w) }

func notImplemented(w http.ResponseWriter) {
	writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "not implemented"})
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
