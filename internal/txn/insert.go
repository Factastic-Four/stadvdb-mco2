package txn

import (
	"context"
	"database/sql"
	"fmt"
	"sync"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/fragment"
)

var (
	idMu    sync.Mutex
	nextIDs = map[string]int64{}
)

// Get base ID to increment from
func nodeBaseID(role string) (int64, error) {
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
func allocateNextID(ctx context.Context, tx *sql.Tx, role string) (int64, error) {
	baseStart, err := nodeBaseID(role)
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
