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
func SetDefaultSender(s *Sender) {
	defaultSender.Store(s)
}

// Notify wakes the default sender if one is registered. Safe to call in tests without a sender.
func Notify() {
	if s := defaultSender.Load(); s != nil {
		s.Notify()
	}
}

// PendingCount returns how many outbox entries are still PENDING.
func PendingCount(ctx context.Context, d *sql.DB) (int64, error) {
	var n int64
	err := d.QueryRowContext(ctx, pendingCountQuery).Scan(&n)
	return n, err
}

// Enqueue writes an outbox entry using the caller's transaction, so the data
// change and its log entry commit or roll back together.
func Enqueue(ctx context.Context, tx *sql.Tx, e Entry) error {
	if tx == nil {
		return errors.New("replication enqueue: nil transaction")
	}
	if e.TripID <= 0 {
		return fmt.Errorf("replication enqueue: invalid trip_id %d", e.TripID)
	}
	switch e.Op {
	case "INSERT", "UPDATE", "DELETE":
	default:
		return fmt.Errorf("replication enqueue: invalid op %q", e.Op)
	}
	if e.TargetNode == "" {
		return errors.New("replication enqueue: empty target_node")
	}
	var payload any
	if len(e.Payload) > 0 {
		payload = string(e.Payload)
	}
	_, err := tx.ExecContext(ctx, enqueueQuery, e.TripID, e.Op, payload, e.TargetNode)
	return err
}

// FlushTarget wakes the default sender for a specific target role (or all targets if empty).
func FlushTarget(target string) {
	if s := defaultSender.Load(); s != nil {
		s.FlushTarget(target)
	}
}

// FlushAll wakes all target workers on the default sender, interrupting any backoff.
func FlushAll() {
	if s := defaultSender.Load(); s != nil {
		s.FlushAll()
	}
}
