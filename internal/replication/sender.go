package replication

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"sync"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/peer"
)

const (
	defaultPollInterval = 2 * time.Second
	initialBackoff      = 1 * time.Second
	maxBackoff          = 10 * time.Second
	senderBatchSize     = 100

	selectPendingQuery = `
		SELECT log_id, trip_id, op, payload, target_node
		FROM replication_log
		WHERE target_node = ? AND status = 'PENDING'
		ORDER BY log_id ASC
		LIMIT ?
	`
	markSentQuery = `
		UPDATE replication_log
		SET status = 'SENT', sent_at = CURRENT_TIMESTAMP(6)
		WHERE log_id = ?
	`
	bumpAttemptQuery = `
		UPDATE replication_log
		SET attempts = attempts + 1
		WHERE log_id = ?
	`
)

// PeerPoster sends one Entry to the target node's /internal/replicate endpoint.
type PeerPoster interface {
	Do(ctx context.Context, role, method, path string, body, out any) error
}

// Sender delivers PENDING outbox entries per target node in log_id order.
type Sender struct {
	role         string
	db           *sql.DB
	poster       PeerPoster
	isDown       func() bool
	events       *eventlog.Log
	pollInterval time.Duration
	maxBackoff   time.Duration

	targets    []string
	wakes      map[string]chan struct{}
	forceWakes map[string]chan struct{}
}

// NewSender constructs a Sender for the given node role.
func NewSender(
	cfg config.Config, d *sql.DB, poster PeerPoster, isDown func() bool, events *eventlog.Log,
) *Sender {
	if poster == nil {
		poster = peer.NewClient(cfg)
	}
	targets := targetRolesFor(cfg.Role)
	wakes := make(map[string]chan struct{}, len(targets))
	forceWakes := make(map[string]chan struct{}, len(targets))
	for _, target := range targets {
		wakes[target] = make(chan struct{}, 1)
		forceWakes[target] = make(chan struct{}, 1)
	}
	for _, target := range targets {
		wakes[target] = make(chan struct{}, 1)
	}
	return &Sender{
		role:         cfg.Role,
		db:           d,
		poster:       poster,
		isDown:       isDown,
		events:       events,
		pollInterval: defaultPollInterval,
		maxBackoff:   maxBackoff,
		targets:      targets,
		wakes:        wakes,
		forceWakes:   forceWakes,
	}
}

func targetRolesFor(role string) []string {
	if role == config.RoleCentral {
		return []string{config.RoleFrag2, config.RoleFrag3}
	}
	return []string{config.RoleCentral}
}

// Notify wakes all target workers to flush newly committed outbox rows.
func (s *Sender) Notify() {
	for _, ch := range s.wakes {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Run starts one worker goroutine per target node and blocks until ctx is cancelled.
func (s *Sender) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, target := range s.targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.runTarget(ctx, target)
		}()
	}
	wg.Wait()
}

func (s *Sender) runTarget(ctx context.Context, target string) {
	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()

	wake := s.wakes[target]
	forceWake := s.forceWakes[target]
	backoff := time.Duration(0)
	failing := false

	for {
		if ctx.Err() != nil {
			return
		}
		if s.isDown != nil && s.isDown() {
			backoff = 0
			failing = false
			if !waitIdle(ctx, ticker.C, wake, forceWake) {
				return
			}
			continue
		}

		err := s.flushTarget(ctx, target)
		if err == nil {
			if failing {
				s.logf(eventlog.KindRepl, "replication to %s resumed", target)
				failing = false
			}
			backoff = 0
			if !waitIdle(ctx, ticker.C, wake, forceWake) {
				return
			}
			continue
		}

		if !failing {
			s.logf(eventlog.KindRepl, "replication to %s paused (keeping PENDING): %v", target, err)
			failing = true
		}
		backoff = nextBackoff(backoff, s.maxBackoff)
		if !waitBackoff(ctx, backoff, forceWake) {
			return
		}
		select {
		case <-wake:
		default:
		}
	}
}

func waitIdle(ctx context.Context, tick <-chan time.Time, wake, forceWake <-chan struct{}) bool {
	select {
	case <-ctx.Done():
		return false
	case <-tick:
		return true
	case <-wake:
		return true
	case <-forceWake:
		return true
	}
}

func waitBackoff(ctx context.Context, delay time.Duration, forceWake <-chan struct{}) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	case <-forceWake:
		return true
	}
}

func nextBackoff(current, limit time.Duration) time.Duration {
	if current <= 0 {
		return min(initialBackoff, limit)
	}
	return min(current*2, limit)
}

func (s *Sender) flushTarget(ctx context.Context, target string) error {
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s.isDown != nil && s.isDown() {
			return nil
		}
		entries, err := s.fetchPending(ctx, target)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			return nil
		}
		for _, entry := range entries {
			if s.isDown != nil && s.isDown() {
				return nil
			}
			entry.SourceNode = s.role
			if err := s.deliverOne(ctx, entry); err != nil {
				return err
			}
		}
	}
}

func (s *Sender) fetchPending(ctx context.Context, target string) ([]Entry, error) {
	rows, err := s.db.QueryContext(ctx, selectPendingQuery, target, senderBatchSize)
	if err != nil {
		return nil, fmt.Errorf("query pending for %s: %w", target, err)
	}
	defer rows.Close()

	var entries []Entry
	for rows.Next() {
		var e Entry
		var payload []byte
		if err := rows.Scan(&e.LogID, &e.TripID, &e.Op, &payload, &e.TargetNode); err != nil {
			return nil, fmt.Errorf("scan pending for %s: %w", target, err)
		}
		e.Payload = payload
		entries = append(entries, e)
	}
	return entries, rows.Err()
}

func (s *Sender) deliverOne(ctx context.Context, entry Entry) error {
	err := s.poster.Do(ctx, entry.TargetNode, http.MethodPost, "/internal/replicate", entry, nil)
	if err != nil {
		if _, bumpErr := s.db.ExecContext(ctx, bumpAttemptQuery, entry.LogID); bumpErr != nil {
			return fmt.Errorf("%w (also failed to bump attempts: %v)", err, bumpErr)
		}
		return err
	}
	if _, err := s.db.ExecContext(ctx, markSentQuery, entry.LogID); err != nil {
		return fmt.Errorf("mark log_id %d SENT: %w", entry.LogID, err)
	}
	s.logf(eventlog.KindRepl, "sent %s trip %d (log_id=%d) to %s",
		entry.Op, entry.TripID, entry.LogID, entry.TargetNode)
	return nil
}

func (s *Sender) logf(kind, format string, args ...any) {
	if s.events != nil {
		s.events.Addf(kind, format, args...)
		return
	}
	eventlog.Default().Addf(kind, format, args...)
}

// WithIntervals overrides the idle poll interval and max retry backoff (primarily for tests).
func (s *Sender) WithIntervals(poll, maxBackoff time.Duration) *Sender {
	if poll > 0 {
		s.pollInterval = poll
	}
	if maxBackoff > 0 {
		s.maxBackoff = maxBackoff
	}
	return s
}

// FlushTarget wakes the worker for target immediately, interrupting backoff.
func (s *Sender) FlushTarget(target string) {
	if target == "" {
		s.FlushAll()
		return
	}
	if ch, ok := s.forceWakes[target]; ok {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// FlushAll wakes every target worker immediately, interrupting backoff.
func (s *Sender) FlushAll() {
	for _, ch := range s.forceWakes {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
