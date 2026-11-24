package txn

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/replication"
)

const tripColumns = `trip_id, taxi_type, pickup_datetime, pu_location_id,
	fare_amount, pickup_month, version, updated_at`

var validLevels = map[sql.IsolationLevel]bool{
	sql.LevelReadUncommitted: true, sql.LevelReadCommitted: true,
	sql.LevelRepeatableRead: true, sql.LevelSerializable: true,
}

func checkOptions(opts Options) error {
	if !validLevels[opts.Level] {
		return invalid("isolation level must be one of %v", db.IsolationNames())
	}
	if opts.Hold < 0 || opts.Hold > MaxHold {
		return invalid("hold must be from 0 to %v, got %v", MaxHold, opts.Hold)
	}
	if opts.LockWait < 0 {
		return invalid("lock wait must not be negative, got %v", opts.LockWait)
	}
	return nil
}

func checkTripID(tripID int64) error {
	if tripID < 1 {
		return invalid("trip id must be positive, got %d", tripID)
	}
	return nil
}

func validate(opts Options, tripID int64) error {
	return errors.Join(checkOptions(opts), checkTripID(tripID))
}

func run(
	ctx context.Context, d *sql.DB, op string, opts Options, body func(tx *sql.Tx) error,
) error {
	started := time.Now()
	err := db.WithTx(ctx, d, opts.Level, func(tx *sql.Tx) error {
		if err := setLockWait(ctx, tx, opts.LockWait); err != nil {
			return err
		}
		if err := body(tx); err != nil {
			return err
		}
		return hold(ctx, opts.Hold)
	})
	if err = classify(err); err != nil {
		logFailure(op, opts, time.Since(started), err)
	} else if op != "read" {
		replication.Notify()
	}
	return err
}

func lockWaitSeconds(wait time.Duration) int {
	if wait == 0 {
		wait = DefaultLockWait
	}
	return max(1, int(wait.Round(time.Second)/time.Second))
}

func setLockWait(ctx context.Context, tx *sql.Tx, wait time.Duration) error {
	query := fmt.Sprintf("SET SESSION innodb_lock_wait_timeout = %d", lockWaitSeconds(wait))
	_, err := tx.ExecContext(ctx, query)
	if err != nil {
		return fmt.Errorf("set lock wait timeout: %w", err)
	}
	return nil
}

func hold(ctx context.Context, wait time.Duration) error {
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("hold interrupted: %w", ctx.Err())
	}
}

func logFailure(op string, opts Options, elapsed time.Duration, err error) {
	kind := eventlog.KindError
	if IsConflict(err) {
		kind = eventlog.KindLock
	}
	eventlog.Default().Addf(kind, "%s failed isolation=%s lock=%t duration=%dms: %v",
		op, db.IsolationName(opts.Level), opts.Lock, elapsed.Milliseconds(), err)
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func selectTrip(ctx context.Context, q queryer, tripID int64, forUpdate bool) (Trip, error) {
	return loadTrip(ctx, q, tripID, forUpdate, false)
}

func loadTrip(
	ctx context.Context, q queryer, tripID int64, forUpdate, includeDeleted bool,
) (Trip, error) {
	query := `SELECT ` + tripColumns + ` FROM trips WHERE trip_id = ?`
	if !includeDeleted {
		query += ` AND deleted = 0`
	}
	if forUpdate {
		query += ` FOR UPDATE`
	}
	var t Trip
	err := q.QueryRowContext(ctx, query, tripID).Scan(&t.TripID, &t.TaxiType,
		&t.PickupDatetime, &t.PULocationID, &t.FareAmount, &t.PickupMonth,
		&t.Version, &t.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Trip{}, fmt.Errorf("trip %d: %w", tripID, db.ErrNotFound)
	}
	return t, err
}
