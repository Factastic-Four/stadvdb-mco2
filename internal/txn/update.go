package txn

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/replication"
)

type assignment struct {
	column string
	value  any
}

func (f UpdateFields) assignments() []assignment {
	var given []assignment
	if f.TaxiType != nil {
		given = append(given, assignment{"taxi_type", *f.TaxiType})
	}
	if f.PULocationID != nil {
		given = append(given, assignment{"pu_location_id", *f.PULocationID})
	}
	if f.FareAmount != nil {
		given = append(given, assignment{"fare_amount", *f.FareAmount})
	}

	return given
}

func (f UpdateFields) check() error {
	if len(f.assignments()) == 0 {
		return invalid("nothing to update: set taxi_type, pu_location_id or fare_amount")
	}

	return nil
}

func updateStatement(tripID int64, fields UpdateFields) (string, []any) {
	sets := []string{"version = version + 1", "updated_at = CURRENT_TIMESTAMP(6)"}
	args := []any{}
	for _, change := range fields.assignments() {
		sets = append(sets, change.column+" = ?")
		args = append(args, change.value)
	}

	return "UPDATE trips SET " + strings.Join(sets, ", ") + " WHERE trip_id = ? AND deleted = 0",
		append(args, tripID)
}

func updateBody(
	ctx context.Context, tx *sql.Tx, opts Options, tripID int64, fields UpdateFields,
) (Trip, error) {
	if opts.Lock {
		if _, err := selectTrip(ctx, tx, tripID, true); err != nil {
			return Trip{}, err
		}
	}
	if err := applyUpdate(ctx, tx, tripID, fields); err != nil {
		return Trip{}, err
	}

	trip, err := selectTrip(ctx, tx, tripID, false)
	if err != nil {
		return Trip{}, err
	}

	target, err := targetNode(opts.Role, trip.PickupMonth)
	if err != nil {
		return Trip{}, err
	}

	payload, err := json.Marshal(trip)
	if err != nil {
		return Trip{}, fmt.Errorf("marshal update payload: %w", err)
	}

	if err := replication.Enqueue(ctx, tx, replication.Entry{
		TripID:     trip.TripID,
		Op:         "UPDATE",
		Payload:    payload,
		TargetNode: target,
	}); err != nil {
		return Trip{}, fmt.Errorf("enqueue update replication: %w", err)
	}

	return trip, nil
}

func applyUpdate(ctx context.Context, tx *sql.Tx, tripID int64, fields UpdateFields) error {
	query, args := updateStatement(tripID, fields)
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return fmt.Errorf("trip %d: %w", tripID, db.ErrNotFound)
	}

	return nil
}
