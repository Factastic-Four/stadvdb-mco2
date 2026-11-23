package txn

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/replication"
)

func deleteBody(ctx context.Context, tx *sql.Tx, opts Options, tripID int64) (int, error) {
	if opts.Lock {
		if _, err := selectTrip(ctx, tx, tripID, true); err != nil {
			return 0, err
		}
	}

	const deleteSQL = `
		UPDATE trips
		SET deleted = 1, version = version + 1, updated_at = CURRENT_TIMESTAMP(6)
		WHERE trip_id = ? AND deleted = 0
	`
	result, err := tx.ExecContext(ctx, deleteSQL, tripID)
	if err != nil {
		return 0, fmt.Errorf("delete trip %d: %w", tripID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if affected == 0 {
		return 0, fmt.Errorf("trip %d: %w", tripID, db.ErrNotFound)
	}

	trip, err := loadTrip(ctx, tx, tripID, false, true)
	if err != nil {
		return 0, err
	}

	target, err := targetNode(opts.Role, trip.PickupMonth)
	if err != nil {
		return 0, err
	}

	payload, err := json.Marshal(trip)
	if err != nil {
		return 0, fmt.Errorf("marshal delete payload: %w", err)
	}

	if err := replication.Enqueue(ctx, tx, replication.Entry{
		TripID:     trip.TripID,
		Op:         "DELETE",
		Payload:    payload,
		TargetNode: target,
	}); err != nil {
		return 0, fmt.Errorf("enqueue delete replication: %w", err)
	}

	return trip.Version, nil
}
