// Package replication holds the outbox (replication_log) access, the sender
// goroutine and the receiver handler.
package replication

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"stadvdb-mco2/internal/eventlog"
)

// Entry is one row of replication_log.
type Entry struct {
	LogID      int64  `json:"log_id"`
	TripID     int64  `json:"trip_id"`
	Op         string `json:"op"` // INSERT | UPDATE | DELETE
	Payload    []byte `json:"payload"`
	TargetNode string `json:"target_node"` // central | frag2 | frag3
	SourceNode string `json:"source_node,omitempty"`
}

// TripPayload matches the JSON produced by marshaling txn.Trip.
// Defined separately to avoid a circular dependency with internal/txn.
type TripPayload struct {
	TripID         int64
	TaxiType       int
	PickupDatetime time.Time
	PULocationID   int
	FareAmount     float64
	PickupMonth    int
	Version        int
	UpdatedAt      time.Time
}

const (
	pendingCountQuery = `SELECT COUNT(*) FROM replication_log WHERE status = 'PENDING'`
	enqueueQuery      = `INSERT INTO replication_log (trip_id, op, payload, target_node, status) VALUES (?, ?, ?, ?, 'PENDING')`
)

var defaultSender atomic.Pointer[Sender]

// SetDefaultSender registers the node's sender so committed writes can wake it immediately.
func SetDefaultSender(sender *Sender) {
	defaultSender.Store(sender)
}

// Notify wakes the default sender if one is registered. Safe to call in tests without a sender.
func Notify() {
	if sender := defaultSender.Load(); sender != nil {
		sender.Notify()
	}
}

// FlushTarget wakes the default sender for a specific target role (or all targets if empty).
func FlushTarget(target string) {
	if sender := defaultSender.Load(); sender != nil {
		sender.FlushTarget(target)
	}
}

// FlushAll wakes all target workers on the default sender, interrupting any backoff.
func FlushAll() {
	if sender := defaultSender.Load(); sender != nil {
		sender.FlushAll()
	}
}

// PendingCount returns how many outbox entries are still PENDING.
func PendingCount(ctx context.Context, database *sql.DB) (int64, error) {
	var pending int64
	err := database.QueryRowContext(ctx, pendingCountQuery).Scan(&pending)
	return pending, err
}

// Enqueue writes an outbox entry using the caller's transaction, so the data
// change and its log entry commit or roll back together.
func Enqueue(ctx context.Context, tx *sql.Tx, entry Entry) error {
	if tx == nil {
		return errors.New("replication enqueue: nil transaction")
	}
	if entry.TripID <= 0 {
		return fmt.Errorf("replication enqueue: invalid trip_id %d", entry.TripID)
	}
	if !validOperation(entry.Op) {
		return fmt.Errorf("replication enqueue: invalid op %q", entry.Op)
	}
	if entry.TargetNode == "" {
		return errors.New("replication enqueue: empty target_node")
	}
	var payload any
	if len(entry.Payload) > 0 {
		payload = string(entry.Payload)
	}
	_, err := tx.ExecContext(ctx, enqueueQuery, entry.TripID, entry.Op, payload, entry.TargetNode)
	return err
}

func validOperation(operation string) bool {
	switch operation {
	case "INSERT", "UPDATE", "DELETE":
		return true
	}
	return false
}

func logEvent(events *eventlog.Log, kind, format string, args ...any) {
	if events == nil {
		events = eventlog.Default()
	}
	events.Addf(kind, format, args...)
}
