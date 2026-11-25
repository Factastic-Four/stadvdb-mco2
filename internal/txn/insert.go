package txn

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/fragment"
	"stadvdb-mco2/internal/replication"
)

var (
	idMu    sync.Mutex
	nextIDs = map[string]int64{}
)

func insertBody(
	ctx context.Context, tx *sql.Tx, opts Options, trip Trip, allocatedID *int64,
) (Trip, error) {
	if trip.PickupMonth == 0 && !trip.PickupDatetime.IsZero() {
		trip.PickupMonth = int(trip.PickupDatetime.Month())
	}

	target, err := targetNode(opts.Role, trip.PickupMonth)
	if err != nil {
		return Trip{}, err
	}

	trip.Version = 1
	trip.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)

	if trip.TripID == 0 {
		id, err := allocateNextID(ctx, tx, opts.Role)
		if err != nil {
			return Trip{}, err
		}
		trip.TripID = id
		*allocatedID = id
	}

	const insertSQL = `
		INSERT INTO trips (
			trip_id, taxi_type, pickup_datetime, pu_location_id,
			fare_amount, pickup_month, version, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`
	if _, err := tx.ExecContext(ctx, insertSQL,
		trip.TripID,
		trip.TaxiType,
		trip.PickupDatetime,
		trip.PULocationID,
		trip.FareAmount,
		trip.PickupMonth,
		trip.Version,
		trip.UpdatedAt,
	); err != nil {
		return Trip{}, fmt.Errorf("insert trip %d: %w", trip.TripID, err)
	}

	payload, err := json.Marshal(trip)
	if err != nil {
		return Trip{}, fmt.Errorf("marshal trip payload: %w", err)
	}

	if err := replication.Enqueue(ctx, tx, replication.Entry{
		TripID:     trip.TripID,
		Op:         "INSERT",
		Payload:    payload,
		TargetNode: target,
	}); err != nil {
		return Trip{}, fmt.Errorf("enqueue replication: %w", err)
	}

	return trip, nil
}

// TripIDRangeSize is how many IDs each node owns. Central starts at 1 times this,
// Node 2 at 2 times and Node 3 at 3 times (ALGORITHMS A.1 rule 4). Loaded dataset IDs
// stay below it.
const TripIDRangeSize int64 = 1_000_000_000

func nodeIDRange(role string) (start, end int64, err error) {
	switch role {
	case config.RoleCentral:
		start = 1 * TripIDRangeSize
	case config.RoleFrag2:
		start = 2 * TripIDRangeSize
	case config.RoleFrag3:
		start = 3 * TripIDRangeSize
	default:
		return 0, 0, fmt.Errorf("Unknown node role \"%q\"", role)
	}
	return start, start + TripIDRangeSize, nil
}

// Allocate next ID for a row, from the node's own range
func allocateNextID(ctx context.Context, tx *sql.Tx, role string) (int64, error) {
	start, end, err := nodeIDRange(role)
	if err != nil {
		return 0, err
	}

	idMu.Lock()
	defer idMu.Unlock()

	next, ok := nextIDs[role]
	if !ok {
		var maxInRange int64
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(trip_id), 0) FROM trips WHERE trip_id >= ? AND trip_id < ?`,
			start, end).Scan(&maxInRange); err != nil {
			return 0, fmt.Errorf("Query max trip_id: \"%w\"", err)
		}
		next = max(start, maxInRange+1)
	}
	if next >= end {
		return 0, fmt.Errorf("Node %s has used all trip IDs in its range", role)
	}

	nextIDs[role] = next + 1
	return next, nil
}

// releaseID takes back an ID after its insert rolled back, so the next attempt gets it
// again. If a later ID was handed out meanwhile, the counter stays and the ID is skipped.
func releaseID(role string, id int64) {
	idMu.Lock()
	defer idMu.Unlock()

	if id != 0 && nextIDs[role] == id+1 {
		nextIDs[role] = id
	}
}

// Determine node owner of row
func targetNode(role string, pickupMonth int) (string, error) {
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
