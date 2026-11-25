// Package txn contains the transaction scenarios used by the API and test cases.
// All functions are stubs.
package txn

import (
	"context"
	"database/sql"
	"errors"

	"stadvdb-mco2/internal/db"
)

// Read returns one trip.
//
// TODO: SELECT the row inside a transaction at the requested isolation level
// (optionally holding it open for HoldMillis to create overlap in tests) and
// return the row plus the version seen. On central read locally; on a fragment
// node read locally if the row belongs here, else forward to the owner.
func Read(ctx context.Context, d *sql.DB, opts Options, tripID int64) (Trip, error) {
	if err := validate(opts, tripID); err != nil {
		return Trip{}, err
	}
	var trip Trip
	err := run(ctx, d, "read", opts, func(tx *sql.Tx) (err error) {
		trip, err = selectTrip(ctx, tx, tripID, false)
		return err
	}, nothingToUndo)
	return trip, err
}

// Update changes fields of one trip and queues its replication.
//
// TODO: in one transaction at the requested isolation level: SELECT ... FOR
// UPDATE the row, apply the change, bump version, call replication.Enqueue for
// every target node, commit. Support a HoldMillis delay before commit so tests
// can force overlapping write+write and read+write cases.
func Update(
	ctx context.Context, d *sql.DB, opts Options, tripID int64, fields UpdateFields,
) (Trip, error) {
	if err := errors.Join(validate(opts, tripID), fields.check()); err != nil {
		return Trip{}, err
	}
	runOpts := opts
	if fields.FareDelta != nil {
		runOpts.Hold = 0
	}
	var trip Trip
	err := run(ctx, d, "update", runOpts, func(tx *sql.Tx) (err error) {
		trip, err = updateBody(ctx, tx, opts, tripID, fields)
		return err
	}, nothingToUndo)
	return trip, err
}

// Delete removes one trip and queues its replication.
//
// TODO: same shape as Update, with op DELETE.
func Delete(ctx context.Context, d *sql.DB, opts Options, tripID int64) (int, error) {
	if err := validate(opts, tripID); err != nil {
		return 0, err
	}

	var version int
	err := run(ctx, d, "delete", opts, func(tx *sql.Tx) (err error) {
		version, err = deleteBody(ctx, tx, opts, tripID)
		return err
	}, nothingToUndo)

	return version, err
}

// Insert adds one trip and queues its replication.
func Insert(ctx context.Context, d *sql.DB, opts Options, trip Trip) (Trip, error) {
	checkID := trip.TripID
	if checkID == 0 {
		checkID = 1
	}
	if err := validate(opts, checkID); err != nil {
		return Trip{}, err
	}

	var created Trip
	var allocatedID int64
	err := run(ctx, d, "insert", opts, func(tx *sql.Tx) (err error) {
		created, err = insertBody(ctx, tx, opts, trip, &allocatedID)
		return err
	}, func() { releaseID(opts.Role, allocatedID) })

	return created, err
}

// RunConcurrent runs the given functions at the same time and waits for all.
//
// TODO: start all funcs behind a shared start barrier (sync.WaitGroup + closed
// channel), collect each one's error and duration; used by the concurrency
// test cases to get real overlap.
func RunConcurrent(ctx context.Context, fns ...func(context.Context) error) []error {
	return []error{db.ErrNotImplemented}
}
