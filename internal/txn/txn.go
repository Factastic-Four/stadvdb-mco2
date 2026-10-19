// Package txn contains the transaction scenarios used by the API and test cases.
// All functions are stubs.
package txn

import (
	"context"
	"database/sql"

	"stadvdb-mco2/internal/db"
)

// Read returns one trip.
//
// TODO: SELECT the row inside a transaction at the requested isolation level
// (optionally holding it open for HoldMillis to create overlap in tests) and
// return the row plus the version seen. On central read locally; on a fragment
// node read locally if the row belongs here, else forward to the owner.
func Read(ctx context.Context, d *sql.DB, level sql.IsolationLevel, tripID int64) error {
	return db.ErrNotImplemented
}

// Update changes fields of one trip and queues its replication.
//
// TODO: in one transaction at the requested isolation level: SELECT ... FOR
// UPDATE the row, apply the change, bump version, call replication.Enqueue for
// every target node, commit. Support a HoldMillis delay before commit so tests
// can force overlapping write+write and read+write cases.
func Update(ctx context.Context, d *sql.DB, level sql.IsolationLevel, tripID int64, fields map[string]any) error {
	return db.ErrNotImplemented
}

// Delete removes one trip and queues its replication.
//
// TODO: same shape as Update, with op DELETE.
func Delete(ctx context.Context, d *sql.DB, level sql.IsolationLevel, tripID int64) error {
	return db.ErrNotImplemented
}

// RunConcurrent runs the given functions at the same time and waits for all.
//
// TODO: start all funcs behind a shared start barrier (sync.WaitGroup + closed
// channel), collect each one's error and duration; used by the concurrency
// test cases to get real overlap.
func RunConcurrent(ctx context.Context, fns ...func(context.Context) error) []error {
	return []error{db.ErrNotImplemented}
}
