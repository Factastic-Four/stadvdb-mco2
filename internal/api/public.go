package api

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"stadvdb-mco2/internal/status"
	"stadvdb-mco2/internal/web"
)

const (
	publicRate        = 10
	publicBurst       = 20
	publicConcurrency = 16
	maxTrackedClients = 10000
	idleClientAfter   = time.Minute
	redacted          = "[hidden]"
)

type publicKey struct{}

type statusView struct {
	status.Status
	Public bool
}

func isPublic(r *http.Request) bool {
	public, _ := r.Context().Value(publicKey{}).(bool)
	return public
}

func (s *Server) statusViewFor(r *http.Request) statusView {
	return statusView{Status: s.status(r.Context()), Public: isPublic(r)}
}

func (s *Server) publicRoutes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /cluster", s.cluster)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(web.Static())))
	mux.HandleFunc("GET /fragments/status", s.statusFragment)
	mux.HandleFunc("GET /fragments/log", s.logFragment)
	mux.HandleFunc("GET /fragments/trips", s.tripsFragment)
	mux.HandleFunc("GET /fragments/cluster", s.clusterFragment)
	mux.HandleFunc("GET /fragments/cluster-log", s.clusterLogFragment)
	mux.HandleFunc("GET /fragments/conflicts", s.conflictsFragment)
	readOnly := s.simulatedCrash(mux)
	if s.cfg.PublicCrashToken == "" {
		return readOnly
	}
	routes := http.NewServeMux()
	routes.Handle("POST "+crashPath, s.newCrashGate(time.Now))
	routes.Handle("/", readOnly)
	return routes
}

func (s *Server) PublicHandler() http.Handler {
	handler := s.redact(s.publicRoutes())
	handler = limitConcurrency(publicConcurrency, handler)
	handler = newRateLimiter(publicRate, publicBurst, time.Now).wrap(handler)
	return publicOnly(s.cfg.PublicCrashToken != "", handler)
}

func publicOnly(crashEnabled bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Robots-Tag", "noindex")
		allowed := http.MethodGet
		if r.URL.Path == crashPath {
			if !crashEnabled {
				http.NotFound(w, r)
				return
			}
			allowed = http.MethodPost
		}
		if r.Method != allowed {
			w.Header().Set("Allow", allowed)
			http.Error(w, "read-only view", http.StatusMethodNotAllowed)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), publicKey{}, true)))
	})
}

func limitConcurrency(limit int, next http.Handler) http.Handler {
	slots := make(chan struct{}, limit)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			next.ServeHTTP(w, r)
		default:
			http.Error(w, "busy, try again", http.StatusServiceUnavailable)
		}
	})
}

type bucket struct {
	tokens float64
	seen   time.Time
}

type rateLimiter struct {
	lock        sync.Mutex
	clients     map[string]*bucket
	rate, burst float64
	now         func() time.Time
}

func newRateLimiter(rate, burst int, now func() time.Time) *rateLimiter {
	return &rateLimiter{
		clients: map[string]*bucket{}, rate: float64(rate), burst: float64(burst), now: now,
	}
}

func (limiter *rateLimiter) allow(client string) bool {
	limiter.lock.Lock()
	defer limiter.lock.Unlock()
	now := limiter.now()
	if len(limiter.clients) >= maxTrackedClients {
		limiter.forgetIdle(now)
	}
	current := limiter.clients[client]
	if current == nil {
		current = &bucket{tokens: limiter.burst, seen: now}
		limiter.clients[client] = current
	}
	refill := now.Sub(current.seen).Seconds() * limiter.rate
	current.tokens = min(limiter.burst, current.tokens+refill)
	current.seen = now
	if current.tokens < 1 {
		return false
	}
	current.tokens--
	return true
}

func (limiter *rateLimiter) forgetIdle(now time.Time) {
	for client, current := range limiter.clients {
		if now.Sub(current.seen) > idleClientAfter {
			delete(limiter.clients, client)
		}
	}
}

func (limiter *rateLimiter) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !limiter.allow(clientAddress(r)) {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "too many requests", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) privateValues() []string {
	values := []string{s.cfg.ClusterSecret}
	for _, peerURL := range []string{
		s.cfg.PeerCentralURL, s.cfg.PeerFrag2URL, s.cfg.PeerFrag3URL,
	} {
		if parsed, err := url.Parse(peerURL); err == nil {
			values = append(values, parsed.Host, parsed.Hostname())
		}
	}
	values = slices.DeleteFunc(values, func(value string) bool { return value == "" })
	slices.SortStableFunc(values, func(a, b string) int { return len(b) - len(a) })
	return values
}

func redactor(values []string) *strings.Replacer {
	var pairs []string
	for _, value := range values {
		for _, form := range []string{value, template.HTMLEscapeString(value), url.QueryEscape(value)} {
			pairs = append(pairs, form, redacted)
		}
	}
	return strings.NewReplacer(pairs...)
}

type bufferedResponse struct {
	http.ResponseWriter
	body bytes.Buffer
	code int
}

func (response *bufferedResponse) WriteHeader(code int) { response.code = code }

func (response *bufferedResponse) Write(data []byte) (int, error) {
	return response.body.Write(data)
}

func (s *Server) redact(next http.Handler) http.Handler {
	replacer := redactor(s.privateValues())
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buffered := &bufferedResponse{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(buffered, r)
		w.Header().Del("Content-Length")
		w.WriteHeader(buffered.code)
		replacer.WriteString(w, buffered.body.String())
	})
}
