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
	replicatePath       = "/internal/replicate"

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
	database     *sql.DB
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
	cfg config.Config, database *sql.DB, poster PeerPoster, isDown func() bool, events *eventlog.Log,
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

	return &Sender{
		role:         cfg.Role,
		database:     database,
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

// WithIntervals overrides the idle poll interval and max retry backoff (primarily for tests).
func (sender *Sender) WithIntervals(poll, backoffLimit time.Duration) *Sender {
	if poll > 0 {
		sender.pollInterval = poll
	}
	if backoffLimit > 0 {
		sender.maxBackoff = backoffLimit
	}
	return sender
}

// Notify wakes all target workers to flush newly committed outbox rows.
func (sender *Sender) Notify() {
	wakeAll(sender.wakes)
}

// FlushAll wakes every target worker immediately, interrupting any backoff.
func (sender *Sender) FlushAll() {
	wakeAll(sender.forceWakes)
}

// FlushTarget wakes the worker for target immediately, interrupting backoff.
func (sender *Sender) FlushTarget(target string) {
	if target == "" {
		sender.FlushAll()
		return
	}
	wake(sender.forceWakes[target])
}

func wakeAll(channels map[string]chan struct{}) {
	for _, channel := range channels {
		wake(channel)
	}
}

func wake(channel chan struct{}) {
	select {
	case channel <- struct{}{}:
	default:
	}
}

// Run starts one worker goroutine per target node and blocks until ctx is cancelled.
func (sender *Sender) Run(ctx context.Context) {
	var workers sync.WaitGroup
	for _, target := range sender.targets {
		workers.Add(1)
		go func() {
			defer workers.Done()
			sender.runTarget(ctx, target)
		}()
	}
	workers.Wait()
}

func (sender *Sender) runTarget(ctx context.Context, target string) {
	ticker := time.NewTicker(sender.pollInterval)
	defer ticker.Stop()

	wakeChannel := sender.wakes[target]
	forceWakeChannel := sender.forceWakes[target]
	backoff := time.Duration(0)
	failing := false

	for ctx.Err() == nil {
		if sender.nodeIsDown() {
			backoff, failing = 0, false
			if !waitIdle(ctx, ticker.C, wakeChannel, forceWakeChannel) {
				return
			}
			continue
		}

		err := sender.flushTarget(ctx, target)
		if err == nil {
			if failing {
				sender.logEvent(eventlog.KindRepl, "replication to %s resumed", target)
			}
			backoff, failing = 0, false
			if !waitIdle(ctx, ticker.C, wakeChannel, forceWakeChannel) {
				return
			}
			continue
		}

		if !failing {
			sender.logEvent(eventlog.KindRepl, "replication to %s paused (keeping PENDING): %v", target, err)
			failing = true
		}
		backoff = nextBackoff(backoff, sender.maxBackoff)
		if !waitBackoff(ctx, backoff, forceWakeChannel) {
			return
		}
		drain(wakeChannel)
	}
}

func (sender *Sender) nodeIsDown() bool {
	return sender.isDown != nil && sender.isDown()
}

func drain(channel <-chan struct{}) {
	select {
	case <-channel:
	default:
	}
}

func waitIdle(
	ctx context.Context, tick <-chan time.Time, wakeChannel, forceWakeChannel <-chan struct{},
) bool {
	select {
	case <-ctx.Done():
		return false
	case <-tick:
		return true
	case <-wakeChannel:
		return true
	case <-forceWakeChannel:
		return true
	}
}

func waitBackoff(ctx context.Context, delay time.Duration, forceWakeChannel <-chan struct{}) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	case <-forceWakeChannel:
		return true
	}
}

func nextBackoff(current, limit time.Duration) time.Duration {
	if current <= 0 {
		return min(initialBackoff, limit)
	}
	return min(current*2, limit)
}

// flushTarget delivers every PENDING entry for target in log_id order and stops
// at the first failure, so a later entry never overtakes an earlier one.
func (sender *Sender) flushTarget(ctx context.Context, target string) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if sender.nodeIsDown() {
			return nil
		}
		entries, err := sender.fetchPending(ctx, target)
		if err != nil || len(entries) == 0 {
			return err
		}
		for _, entry := range entries {
			if sender.nodeIsDown() {
				return nil
			}
			entry.SourceNode = sender.role
			if err := sender.deliverOne(ctx, entry); err != nil {
				return err
			}
		}
	}
}

func (sender *Sender) fetchPending(ctx context.Context, target string) ([]Entry, error) {
	rows, err := sender.database.QueryContext(ctx, selectPendingQuery, target, senderBatchSize)
	if err != nil {
		return nil, fmt.Errorf("query pending for %s: %w", target, err)
	}
	defer rows.Close()

	var entries []Entry
	for rows.Next() {
		var entry Entry
		if err := rows.Scan(
			&entry.LogID, &entry.TripID, &entry.Op, &entry.Payload, &entry.TargetNode,
		); err != nil {
			return nil, fmt.Errorf("scan pending for %s: %w", target, err)
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func (sender *Sender) deliverOne(ctx context.Context, entry Entry) error {
	err := sender.poster.Do(ctx, entry.TargetNode, http.MethodPost, replicatePath, entry, nil)
	if err != nil {
		return sender.recordFailedAttempt(ctx, entry, err)
	}
	if _, err := sender.database.ExecContext(ctx, markSentQuery, entry.LogID); err != nil {
		return fmt.Errorf("mark log_id %d SENT: %w", entry.LogID, err)
	}
	sender.logEvent(eventlog.KindRepl, "sent %s trip %d (log_id=%d) to %s",
		entry.Op, entry.TripID, entry.LogID, entry.TargetNode)
	return nil
}

func (sender *Sender) recordFailedAttempt(ctx context.Context, entry Entry, cause error) error {
	if _, err := sender.database.ExecContext(ctx, bumpAttemptQuery, entry.LogID); err != nil {
		return fmt.Errorf("%w (also failed to bump attempts: %v)", cause, err)
	}
	return cause
}

func (sender *Sender) logEvent(kind, format string, args ...any) {
	logEvent(sender.events, kind, format, args...)
}
