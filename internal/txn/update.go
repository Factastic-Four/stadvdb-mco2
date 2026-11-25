package txn

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/replication"
)

const MaxFare = 99999999.99

func CheckFare(value float64) error {
	if value < 0 || value > MaxFare {
		return fmt.Errorf("fare_amount must be from 0 to %.2f, got %v", MaxFare, value)
	}
	return nil
}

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
	if f.FareAmount != nil && f.FareDelta != nil {
		return invalid("set fare_amount or fare_delta, not both")
	}
	if len(f.assignments()) == 0 && f.FareDelta == nil {
		return invalid(
			"nothing to update: set taxi_type, pu_location_id, fare_amount or fare_delta")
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
	switch {
	case fields.FareDelta != nil:
		resolved, err := resolveDelta(ctx, tx, opts, tripID, fields)
		if err != nil {
			return Trip{}, err
		}
		fields = resolved
	case opts.Lock:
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

func resolveDelta(
	ctx context.Context, tx *sql.Tx, opts Options, tripID int64, fields UpdateFields,
) (UpdateFields, error) {
	trip, err := selectTrip(ctx, tx, tripID, opts.Lock)
	if err != nil {
		return fields, err
	}
	fare := math.Round((trip.FareAmount+*fields.FareDelta)*100) / 100
	if err := CheckFare(fare); err != nil {
		return fields, invalid("%v", err)
	}
	fields.FareAmount, fields.FareDelta = &fare, nil
	return fields, hold(ctx, opts.Hold)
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
