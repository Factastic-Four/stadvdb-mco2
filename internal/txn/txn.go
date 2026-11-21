// Package txn contains the transaction scenarios used by the API and test cases.
// All functions are stubs.
package txn

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/fragment"
	"stadvdb-mco2/internal/replication"
)

var (
	idMu    sync.Mutex
	nextIDs = map[string]int64{}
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
	})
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
	var trip Trip
	err := run(ctx, d, "update", opts, func(tx *sql.Tx) (err error) {
		trip, err = updateBody(ctx, tx, opts, tripID, fields)
		return err
	})
	return trip, err
}

// Delete removes one trip and queues its replication.
//
// TODO: same shape as Update, with op DELETE.
func Delete(ctx context.Context, d *sql.DB, opts Options, tripID int64) (int, error) {
	return 0, db.ErrNotImplemented
}

// Insert adds one trip and queues its replication.
//
// TODO (team decision, see docs/DESIGN.md): how a new trip_id is allocated. trip.TripID is 0
// when the client did not send one.
func Insert(ctx context.Context, d *sql.DB, opts Options, trip Trip) (Trip, error) {
	if trip.PickupMonth == 0 && !trip.PickupDatetime.IsZero() {
		trip.PickupMonth = int(trip.PickupDatetime.Month())
	}

	targetNode, err := TargetNode(opts.Role, trip.PickupMonth)
	if err != nil {
		return Trip{}, err
	}

	trip.Version = 1
	trip.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)

	err = db.WithTx(ctx, d, opts.Level, func(tx *sql.Tx) error {
		if trip.TripID == 0 {
			id, err := AllocateNextID(ctx, tx, opts.Role)
			if err != nil {
				return err
			}
			trip.TripID = id
		}

		const sql = `
			INSERT INTO trips (
				trip_id, taxi_type, pickup_wait_time, pu_location_id,
				fare_amount, pickup_month, version, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`
		_, err := tx.ExecContext(ctx, sql,
			trip.TripID,
			trip.TaxiType,
			trip.PickupDatetime,
			trip.PULocationID,
			trip.FareAmount,
			trip.PickupMonth,
			trip.Version,
			trip.UpdatedAt,
		)
		if err != nil {
			return fmt.Errorf("Insert trip %d: \"%w\"", trip.TripID, err)
		}

		payload, err := json.Marshal(trip)
		if err != nil {
			return fmt.Errorf("Marshal trip payload: \"%w\"", err)
		}

		err = replication.Enqueue(ctx, tx, replication.Entry{
			TripID:     trip.TripID,
			Op:         "INSERT",
			Payload:    payload,
			TargetNode: targetNode,
		})
		if err != nil {
			return fmt.Errorf("enqueue replication: %w", err)
		}

		if opts.Hold > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(opts.Hold):
			}
		}

		return nil
	})
	if err != nil {
		return Trip{}, err
	}

	// return Trip{}, db.ErrNotImplemented
	return trip, nil
}

// RunConcurrent runs the given functions at the same time and waits for all.
//
// TODO: start all funcs behind a shared start barrier (sync.WaitGroup + closed
// channel), collect each one's error and duration; used by the concurrency
// test cases to get real overlap.
func RunConcurrent(ctx context.Context, fns ...func(context.Context) error) []error {
	return []error{db.ErrNotImplemented}
}

// Get base ID to increment from
func NodeBaseID(role string) (int64, error) {
	switch role {
	case config.RoleCentral:
		return 1_000_000, nil
	case config.RoleFrag2:
		return 1_000_001, nil
	case config.RoleFrag3:
		return 1_000_002, nil
	default:
		return 0, fmt.Errorf("Unknown node role \"%q\"", role)
	}
}

// Allocate next ID for a row
func AllocateNextID(ctx context.Context, tx *sql.Tx, role string) (int64, error) {
	baseStart, err := NodeBaseID(role)
	if err != nil {
		return 0, err
	}

	idMu.Lock()
	defer idMu.Unlock()

	if current, ok := nextIDs[role]; ok {
		nextIDs[role] = current + 3
		return current, nil
	}

	var localMaxID int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(trip_id), 0) FROM trips`).Scan(&localMaxID); err != nil {
		return 0, fmt.Errorf("Query max trip_id: \"%w\"", err)
	}

	first := baseStart
	for first <= localMaxID {
		first += 3
	}

	nextIDs[role] = first + 3
	return first, nil
}

// Determine node owner of row
func TargetNode(role string, pickupMonth int) (string, error) {
	owner, err := fragment.Owner(fragment.Row{PickupMonth: pickupMonth})
	if err != nil {
		return "", err
	}

	if role == config.RoleCentral {
		return owner, nil
	}

	if role != owner {
		return "", fmt.Errorf("Node %s does not own pickup_month %d (owned by %s)", role, pickupMonth, owner)
	}

	return config.RoleCentral, nil
}
