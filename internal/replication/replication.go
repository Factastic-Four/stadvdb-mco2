// Package replication holds the outbox (replication_log) access, the sender
// goroutine and the receiver handler. Only PendingCount is real; the rest are stubs.
package replication

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	//"stadvdb-mco2/internal/db"
)

// Entry is one row of replication_log.
type Entry struct {
	LogID      int64
	TripID     int64
	Op         string // INSERT | UPDATE | DELETE
	Payload    []byte // JSON of the full row after the change (nil for DELETE)
	TargetNode string // central | frag2 | frag3
}

const pendingCountQuery = `SELECT COUNT(*) FROM replication_log WHERE status = 'PENDING'`
const enqueueQuery = `INSERT INTO replication_log (trip_id, op, payload, target_node, status) VALUES (?, ?, ?, ?, 'PENDING')`

// PendingCount returns how many outbox entries are still PENDING.
func PendingCount(ctx context.Context, d *sql.DB) (int64, error) {
	var n int64
	err := d.QueryRowContext(ctx, pendingCountQuery).Scan(&n)
	return n, err
}

// Enqueue writes an outbox entry using the caller's transaction, so the data
// change and its log entry commit or roll back together.
//
// TODO: INSERT INTO replication_log (trip_id, op, payload, target_node) inside tx.
// Called by the update/delete scenarios in internal/txn, once per target node
// (see docs/ALGORITHMS.md).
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

// RunSender is the background goroutine that delivers PENDING entries.
//
// TODO: loop until ctx is cancelled: select PENDING rows per target_node ordered
// by log_id, POST each to <peer>/internal/replicate, mark SENT (set sent_at) on a
// 2xx answer, otherwise bump attempts and leave PENDING (mark FAILED after a
// configurable number of attempts). Never deliver out of order per target.
// Skip delivery while the simulated-crash flag is set.
func RunSender(ctx context.Context, d *sql.DB) {
	log.Println("replication sender: stub, not delivering anything yet")
}

// Receiver handles POST /internal/replicate on the node that receives a change.
type Receiver struct {
	DB *sql.DB
}

// ServeHTTP applies one replicated change.
//
// TODO: decode the Entry JSON; in one transaction apply INSERT/UPDATE/DELETE to
// trips idempotently (ignore the change if the local version is >= the incoming
// version), then answer 200. Answer 5xx on any failure so the sender retries.
// Must NOT enqueue further outbox entries (no replication loops).
func (r *Receiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	http.Error(w, `{"error":"not implemented"}`, http.StatusNotImplemented)
}
