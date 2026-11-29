package api

import (
	"crypto/sha256"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/eventlog"
)

const (
	crashPath        = "/crash"
	crashWindow      = time.Minute
	crashesPerWindow = 1
	wrongPerWindow   = 5
	maxCrashForm     = 4 << 10
)

func (s *Server) setDown(down bool) uint64 {
	s.downLock.Lock()
	defer s.downLock.Unlock()
	return s.setDownLocked(down)
}

func (s *Server) setDownLocked(down bool) uint64 {
	s.downEpoch++
	s.down.Store(down)
	s.events.Add(eventlog.KindNode, downMessage(down))
	if !down {
		s.recoveries.Go(s.runRecovery)
	}
	return s.downEpoch
}

func (s *Server) recoverIfUnchanged(epoch uint64) {
	s.downLock.Lock()
	defer s.downLock.Unlock()
	if s.downEpoch == epoch && s.ctx.Err() == nil {
		s.setDownLocked(false)
	}
}

type windowCounter struct {
	limit int
	now   func() time.Time
	hits  map[string][]time.Time
}

func newWindowCounter(limit int, now func() time.Time) *windowCounter {
	return &windowCounter{limit: limit, now: now, hits: map[string][]time.Time{}}
}

func (counter *windowCounter) recent(client string) []time.Time {
	var kept []time.Time
	for _, hit := range counter.hits[client] {
		if counter.now().Sub(hit) < crashWindow {
			kept = append(kept, hit)
		}
	}
	if len(kept) == 0 {
		delete(counter.hits, client)
	} else {
		counter.hits[client] = kept
	}
	return kept
}

func (counter *windowCounter) full(client string) bool {
	return len(counter.recent(client)) >= counter.limit
}

func (counter *windowCounter) add(client string) {
	if len(counter.hits) >= maxTrackedClients {
		for tracked := range counter.hits {
			counter.recent(tracked)
		}
	}
	counter.hits[client] = append(counter.hits[client], counter.now())
}

type crashGate struct {
	server         *Server
	lock           sync.Mutex
	wrong, crashes *windowCounter
}

func (s *Server) newCrashGate(now func() time.Time) *crashGate {
	return &crashGate{
		server: s, wrong: newWindowCounter(wrongPerWindow, now),
		crashes: newWindowCounter(crashesPerWindow, now),
	}
}

func tokenMatches(expected, given string) bool {
	want, got := sha256.Sum256([]byte(expected)), sha256.Sum256([]byte(given))
	return secretMatches(string(want[:]), string(got[:]))
}

func clientAddress(r *http.Request) string {
	client, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return client
}

func answer(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(code)
	io.WriteString(w, message)
}

func refuse(w http.ResponseWriter, client string, code int, message string) {
	log.Printf("public crash refused: ip=%s status=%d reason=%q", client, code, message)
	answer(w, code, message)
}

func (gate *crashGate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	client := clientAddress(r)
	r.Body = http.MaxBytesReader(w, r.Body, maxCrashForm)
	given := r.PostFormValue("token")

	gate.lock.Lock()
	defer gate.lock.Unlock()
	switch {
	case gate.wrong.full(client):
		refuse(w, client, http.StatusTooManyRequests, "too many wrong tokens, wait a minute")
	case !tokenMatches(gate.server.cfg.PublicCrashToken, given):
		gate.wrong.add(client)
		refuse(w, client, http.StatusForbidden, "wrong token")
	case gate.crashes.full(client):
		refuse(w, client, http.StatusTooManyRequests, "one crash per minute, wait and try again")
	default:
		gate.crash(w, r, client)
	}
}

func (gate *crashGate) blocker(r *http.Request) string {
	if gate.server.Down() {
		return "this node is already down, wait until it recovers"
	}
	for _, node := range gate.server.collectCluster(r.Context()) {
		switch {
		case !node.Reachable:
			return fmt.Sprintf("cannot confirm that %s is up, so no crash was made", node.Role)
		case !node.Status.Up:
			return fmt.Sprintf("%s is already down, only one crash at a time", node.Role)
		}
	}
	return ""
}

func (gate *crashGate) crash(w http.ResponseWriter, r *http.Request, client string) {
	if reason := gate.blocker(r); reason != "" {
		refuse(w, client, http.StatusConflict, reason)
		return
	}
	server := gate.server
	lasts := server.cfg.PublicCrashFor
	if lasts <= 0 {
		lasts = config.DefaultPublicCrashSeconds * time.Second
	}
	gate.crashes.add(client)
	epoch := server.setDown(true)
	time.AfterFunc(lasts, func() { server.recoverIfUnchanged(epoch) })
	server.events.Addf(eventlog.KindNode, "crash from the public view, recovery in %s", lasts)
	log.Printf("public crash: ip=%s lasts=%s", client, lasts)
	answer(w, http.StatusOK, fmt.Sprintf("this node is down and recovers by itself in %s", lasts))
}
