package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/fragment"
	"stadvdb-mco2/internal/peer"
)

const (
	forwardedHeader   = "X-Forwarded-Trip"
	maxForwardedBytes = 1 << 20
	hasTripQuery      = `SELECT EXISTS(SELECT 1 FROM trips WHERE trip_id = ?)`
)

type destination struct {
	tripID   int64
	month    int
	readOnly bool
}

type peerAnswer struct {
	status      int
	contentType string
	retries     string
	body        []byte
	sent        bool
	err         error
}

func (a peerAnswer) down() bool {
	if a.err != nil {
		return !a.sent
	}
	return a.status == http.StatusServiceUnavailable
}

func (s *Server) forward(w http.ResponseWriter, r *http.Request, dest destination) bool {
	if s.cfg.PeerCentralURL == "" || r.Header.Get(forwardedHeader) != "" {
		return false
	}
	held, err := s.holds(r.Context(), dest)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return true
	}
	if held {
		return false
	}
	body, err := readBody(w, r)
	if err != nil {
		writeBodyError(w, err)
		return true
	}
	s.relay(w, r, body, dest.readOnly)

	return true
}

func (s *Server) holds(ctx context.Context, dest destination) (bool, error) {
	if s.cfg.Role == config.RoleCentral {
		return true, nil
	}
	if dest.tripID == 0 {
		return slices.Contains(fragment.MonthsOf(s.cfg.Role), dest.month), nil
	}
	if s.db == nil {
		return false, nil
	}
	var found bool
	if err := s.db.QueryRowContext(ctx, hasTripQuery, dest.tripID).Scan(&found); err != nil {
		return false, fmt.Errorf("look up trip %d: %w", dest.tripID, err)
	}

	return found, nil
}

func (s *Server) otherFragment() string {
	if s.cfg.Role == config.RoleFrag2 {
		return config.RoleFrag3
	}

	return config.RoleFrag2
}

func (s *Server) relay(w http.ResponseWriter, r *http.Request, body []byte, readOnly bool) {
	for _, role := range []string{config.RoleCentral, s.otherFragment()} {
		answer := s.askPeer(r, role, body)
		logForward(r, role, answer)
		if answer.down() || (readOnly && answer.err != nil) {
			continue
		}
		if answer.err != nil {
			writeError(w, http.StatusGatewayTimeout, fmt.Sprintf(
				"%s did not answer after receiving the write; check the trip before retrying", role))
			return
		}
		w.Header().Set("Content-Type", answer.contentType)
		if answer.retries != "" {
			w.Header().Set(retriesHeader, answer.retries)
		}
		w.WriteHeader(answer.status)
		w.Write(answer.body)
		return
	}

	writeError(w, http.StatusServiceUnavailable, "central and the owner of the trip are unreachable")
}

func (s *Server) askPeer(r *http.Request, role string, body []byte) peerAnswer {
	base, err := peer.NewClient(s.cfg).URL(role)
	if err != nil {
		return peerAnswer{err: err}
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.answerTimeout(r))
	defer cancel()
	var sent atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteHeaders: func() { sent.Store(true) },
	})
	request, err := http.NewRequestWithContext(
		ctx, r.Method, base+r.URL.RequestURI(), bytes.NewReader(body))

	if err != nil {
		return peerAnswer{err: err}
	}

	s.setForwardHeaders(request, r)
	answer := receive(s.forwardClient().Do(request))
	answer.sent = sent.Load()

	return answer
}

func (s *Server) forwardClient() *http.Client {
	dialer := &net.Dialer{Timeout: s.peerTimeout()}
	return &http.Client{Transport: &http.Transport{
		DialContext:         dialer.DialContext,
		TLSHandshakeTimeout: s.peerTimeout(),
		DisableKeepAlives:   true,
	}}
}

// answerTimeout is how long a forwarded call may take: the peer timeout, plus, for every
// attempt the peer may make, the hold and one lock wait per read, capped by the request
// timeout. A write counts one lock wait.
func (s *Server) answerTimeout(r *http.Request) time.Duration {
	hold, err := parseHold(r.URL.Query().Get("hold_ms"))
	if err != nil {
		hold = 0
	}
	perAttempt := hold + lockWaitsFor(r)*s.lockWait()

	return min(s.peerTimeout()+attemptsFor(r)*perAttempt, s.requestTimeout())
}

// lockWaitsFor is 2 for a read that looks at the row twice, else 1.
func lockWaitsFor(r *http.Request) time.Duration {
	reads, err := parseReads(r.URL.Query().Get("reads"))
	if err == nil && strings.HasSuffix(r.URL.Path, "/read") {
		return time.Duration(reads)
	}

	return 1
}

// attemptsFor is 2 for a write that may be repeated after a deadlock, else 1.
func attemptsFor(r *http.Request) time.Duration {
	retry, err := parseRetry(r.URL.Query().Get("retry"))
	if strings.HasSuffix(r.URL.Path, "/read") || (err == nil && !retry) {
		return 1
	}

	return 2
}

func (s *Server) lockWait() time.Duration {
	if s.cfg.LockWait > 0 {
		return s.cfg.LockWait
	}

	return config.DefaultLockWaitSeconds * time.Second
}

func (s *Server) setForwardHeaders(request, original *http.Request) {
	request.Header.Set(forwardedHeader, s.cfg.Role)
	if contentType := original.Header.Get("Content-Type"); contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	if s.cfg.ClusterSecret != "" {
		request.Header.Set(config.ClusterSecretHeader, s.cfg.ClusterSecret)
	}
}

func receive(response *http.Response, err error) peerAnswer {
	if err != nil {
		return peerAnswer{err: err}
	}

	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxForwardedBytes))
	if err != nil {
		err = errors.Join(errors.New("read the peer answer"), err)
	}

	return peerAnswer{
		status:      response.StatusCode,
		contentType: response.Header.Get("Content-Type"),
		retries:     response.Header.Get(retriesHeader),
		body:        body,
		err:         err,
	}
}

func (s *Server) peerTimeout() time.Duration {
	if s.cfg.PeerTimeout > 0 {
		return s.cfg.PeerTimeout
	}

	return config.DefaultPeerTimeoutMS * time.Millisecond
}

func logForward(r *http.Request, role string, answer peerAnswer) {
	if answer.err != nil {
		eventlog.Default().Addf(eventlog.KindError, "forward %s to %s failed: %v",
			r.URL.Path, role, answer.err)
		return
	}

	eventlog.Default().Addf(eventlog.KindTxn, "forward %s to %s result=%d",
		r.URL.Path, role, answer.status)
}
