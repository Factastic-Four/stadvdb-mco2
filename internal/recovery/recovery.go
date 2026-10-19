// Package recovery brings a node back in sync after it was down.
package recovery

import (
	"context"
	"database/sql"

	"stadvdb-mco2/internal/db"
)

// Recover replays the changes this node missed while it was down.
//
// TODO: (1) determine the last log_id applied locally, (2) ask each peer to
// resend its PENDING/FAILED outbox entries addressed to this node in log_id
// order (or pull them), (3) apply them idempotently via the same code path as
// the replication receiver, (4) flush this node's own PENDING outbox, (5) only
// then start accepting normal traffic. Triggered by POST /admin/up and on boot.
// See docs/ALGORITHMS.md (recovery algorithm).
func Recover(ctx context.Context, d *sql.DB) error {
	return db.ErrNotImplemented
}
