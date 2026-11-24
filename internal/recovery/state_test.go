package recovery

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/fragment"
	"stadvdb-mco2/internal/testdb"
	"stadvdb-mco2/internal/txn"
)

const stateTestTimeout = 30 * time.Second

func openStateDB(t *testing.T) *sql.DB {
	t.Helper()
	database := testdb.Open(t, "mco2_recovery_test")
	clearTrips := func() { database.Exec(`DELETE FROM trips`) }
	clearTrips()
	t.Cleanup(clearTrips)
	return database
}

func insertTrip(t *testing.T, database *sql.DB, tripID int64, month, version, deleted int, fare float64) {
	t.Helper()
	_, err := database.Exec(`
		INSERT INTO trips (trip_id, taxi_type, pickup_datetime, pu_location_id,
			fare_amount, pickup_month, version, deleted)
		VALUES (?, 1, '2025-03-04 08:30:00', 161, ?, ?, ?, ?)`,
		tripID, fare, month, version, deleted)
	if err != nil {
		t.Fatal(err)
	}
}

func inspect(t *testing.T, database *sql.DB) NodeState {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), stateTestTimeout)
	defer cancel()
	state, err := InspectState(ctx, database, config.RoleCentral)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestGivenTripsInBothFragments_WhenInspecting_ThenSummariesAreSplitByFragmentMonths(t *testing.T) {
	database := openStateDB(t)
	insertTrip(t, database, 1, 1, 1, 0, 10)
	insertTrip(t, database, 2, 6, 2, 0, 10)
	insertTrip(t, database, 3, 6, 3, 1, 10)
	insertTrip(t, database, 4, 7, 1, 0, 10)
	insertTrip(t, database, 5, 12, 1, 0, 10)

	state := inspect(t, database)

	frag2, frag3 := state.Fragments[fragment.Frag2], state.Fragments[fragment.Frag3]
	if frag2.TotalCount != 3 || frag2.ActiveCount != 2 || frag2.VersionSum != 6 {
		t.Errorf("frag2 summary %+v, want 3 total, 2 active, version sum 6", frag2)
	}
	if frag3.TotalCount != 2 || frag3.ActiveCount != 2 || frag3.VersionSum != 2 {
		t.Errorf("frag3 summary %+v, want 2 total, 2 active, version sum 2", frag3)
	}
}

func TestGivenEmptyTable_WhenInspecting_ThenSummariesAreZeroAndNoRowsAreListed(t *testing.T) {
	state := inspect(t, openStateDB(t))

	for role, summary := range state.Fragments {
		if summary != (FragmentSummary{}) {
			t.Errorf("%s summary %+v, want all zero", role, summary)
		}
	}
	if len(state.ChangedRows) != 0 || state.ChangedRowsTruncated {
		t.Errorf("got %d changed rows (truncated %v), want none", len(state.ChangedRows), state.ChangedRowsTruncated)
	}
}

func TestGivenRowContentChanges_WhenInspecting_ThenTheChecksumChanges(t *testing.T) {
	database := openStateDB(t)
	insertTrip(t, database, 1, 3, 1, 0, 10)
	before := inspect(t, database).Fragments[fragment.Frag2].Checksum

	if _, err := database.Exec(`UPDATE trips SET fare_amount = 11 WHERE trip_id = 1`); err != nil {
		t.Fatal(err)
	}
	after := inspect(t, database).Fragments[fragment.Frag2].Checksum

	if before == after {
		t.Errorf("checksum stayed %d after the fare changed", before)
	}
}

func TestGivenChangedAndUntouchedTrips_WhenInspecting_ThenOnlyChangedDeletedOrGeneratedOnesAreListed(t *testing.T) {
	database := openStateDB(t)
	insertTrip(t, database, 1, 3, 1, 0, 10)
	insertTrip(t, database, 2, 3, 2, 0, 10)
	insertTrip(t, database, 3, 3, 1, 1, 10)
	insertTrip(t, database, txn.TripIDRangeSize, 3, 1, 0, 10)

	state := inspect(t, database)

	var listed []int64
	for _, changed := range state.ChangedRows {
		listed = append(listed, changed.TripID)
	}
	if want := []int64{2, 3, txn.TripIDRangeSize}; fmt.Sprint(listed) != fmt.Sprint(want) {
		t.Errorf("listed %v, want %v in trip_id order", listed, want)
	}
}

func TestGivenMoreChangedRowsThanTheCap_WhenInspecting_ThenTheListIsCutAndFlagged(t *testing.T) {
	database := openStateDB(t)
	total := maxChangedRows + 2
	values := make([]string, total)
	for index := range values {
		values[index] = fmt.Sprintf("(%d, 1, '2025-03-04 08:30:00', 161, 10, 3, 2, 0)", index+1)
	}
	_, err := database.Exec(`INSERT INTO trips (trip_id, taxi_type, pickup_datetime, pu_location_id,
		fare_amount, pickup_month, version, deleted) VALUES ` + strings.Join(values, ","))
	if err != nil {
		t.Fatal(err)
	}

	state := inspect(t, database)

	if len(state.ChangedRows) != maxChangedRows || !state.ChangedRowsTruncated {
		t.Errorf("got %d rows, truncated %v, want %d rows and the truncated flag",
			len(state.ChangedRows), state.ChangedRowsTruncated, maxChangedRows)
	}
	if got := state.Fragments[fragment.Frag2].TotalCount; got != int64(total) {
		t.Errorf("summary counted %d rows, want all %d even when the list is cut", got, total)
	}
}
