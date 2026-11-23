package txn

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/testdb"
)

const (
	testSchema = "mco2_txn_test"
	baseTripID = 7_000_000_000
	missingID  = baseTripID + 999
)

var readCommitted = Options{Level: sql.LevelReadCommitted, Role: config.RoleCentral}

func openDB(t *testing.T) *sql.DB { return testdb.Open(t, testSchema) }

func seedTrip(t *testing.T, d *sql.DB, offset int64) int64 {
	t.Helper()
	id := baseTripID + offset
	testdb.SeedTrip(t, d, id)
	return id
}

func ptr[T any](v T) *T { return &v }

func fare(amount float64) UpdateFields { return UpdateFields{FareAmount: &amount} }

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func mustRead(t *testing.T, d *sql.DB, id int64) Trip {
	t.Helper()
	trip, err := Read(testCtx(t), d, readCommitted, id)
	if err != nil {
		t.Fatal(err)
	}
	return trip
}

func updatePair(
	t *testing.T, d *sql.DB, id int64, first, second Options, delay time.Duration,
) (firstErr, secondErr error) {
	t.Helper()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, firstErr = Update(testCtx(t), d, first, id, fare(20))
	}()
	go func() {
		defer wg.Done()
		time.Sleep(delay)
		_, secondErr = Update(testCtx(t), d, second, id, fare(30))
	}()
	wg.Wait()
	return firstErr, secondErr
}

func TestReadReturnsASeededTrip(t *testing.T) {
	d := openDB(t)
	id := seedTrip(t, d, 1)
	trip := mustRead(t, d, id)
	pickup := trip.PickupDatetime.Format("2006-01-02 15:04:05")
	if trip.TripID != id || trip.TaxiType != 1 || trip.PULocationID != 161 ||
		trip.FareAmount != 10 || trip.PickupMonth != 3 || trip.Version != 1 ||
		pickup != "2025-03-04 08:30:00" || trip.UpdatedAt.IsZero() {
		t.Errorf("unexpected trip %+v", trip)
	}
}

func TestReadOfAMissingTripIsNotFound(t *testing.T) {
	_, err := Read(testCtx(t), openDB(t), readCommitted, missingID)
	if !errors.Is(err, db.ErrNotFound) {
		t.Errorf("got %v, want not found", err)
	}
}

func TestUpdateRaisesVersionByOneChangesOnlyTheGivenFieldsAndReturnsTheRow(t *testing.T) {
	d := openDB(t)
	id := seedTrip(t, d, 2)
	before := mustRead(t, d, id)
	time.Sleep(20 * time.Millisecond)
	got, err := Update(testCtx(t), d, readCommitted, id, fare(25.5))
	if err != nil {
		t.Fatal(err)
	}
	want := before
	want.FareAmount, want.Version, want.UpdatedAt = 25.5, 2, got.UpdatedAt
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if !got.UpdatedAt.After(before.UpdatedAt) {
		t.Errorf("updated_at %v was not refreshed from %v", got.UpdatedAt, before.UpdatedAt)
	}
	if stored := mustRead(t, d, id); stored != got {
		t.Errorf("stored %+v differs from returned %+v", stored, got)
	}
}

func outboxRowsOf(t *testing.T, d *sql.DB, id int64) (rows []struct{ Op, Target, Status, Payload string }) {
	t.Helper()
	result, err := d.QueryContext(testCtx(t),
		`SELECT op, target_node, status, payload FROM replication_log WHERE trip_id = ? ORDER BY log_id`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer result.Close()
	for result.Next() {
		var row struct{ Op, Target, Status, Payload string }
		if err := result.Scan(&row.Op, &row.Target, &row.Status, &row.Payload); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	return rows
}

func TestUpdateQueuesOnePendingUpdateRowForTheOwnerWithTheNewVersion(t *testing.T) {
	d := openDB(t)
	id := seedTrip(t, d, 90)
	t.Cleanup(func() { d.Exec(`DELETE FROM replication_log WHERE trip_id = ?`, id) })
	got, err := Update(testCtx(t), d, readCommitted, id, fare(41))
	if err != nil {
		t.Fatal(err)
	}
	rows := outboxRowsOf(t, d, id)
	if len(rows) != 1 || rows[0].Op != "UPDATE" || rows[0].Status != "PENDING" ||
		rows[0].Target != config.RoleFrag2 {
		t.Fatalf("got outbox %+v, want one PENDING UPDATE row for %s", rows, config.RoleFrag2)
	}
	var queued Trip
	if err := json.Unmarshal([]byte(rows[0].Payload), &queued); err != nil {
		t.Fatal(err)
	}
	if queued.Version != got.Version || queued.FareAmount != 41 || queued.TripID != id {
		t.Errorf("payload %+v, want version %d and fare 41", queued, got.Version)
	}
}

func TestUpdateOnTheOwnerQueuesTheRowForCentral(t *testing.T) {
	d := openDB(t)
	id := seedTrip(t, d, 91)
	t.Cleanup(func() { d.Exec(`DELETE FROM replication_log WHERE trip_id = ?`, id) })
	opts := Options{Level: sql.LevelReadCommitted, Role: config.RoleFrag2}
	if _, err := Update(testCtx(t), d, opts, id, fare(42)); err != nil {
		t.Fatal(err)
	}
	if rows := outboxRowsOf(t, d, id); len(rows) != 1 || rows[0].Target != config.RoleCentral {
		t.Errorf("got outbox %+v, want one row for %s", rows, config.RoleCentral)
	}
}

func TestUpdateOfAMissingTripQueuesNothing(t *testing.T) {
	d := openDB(t)
	if _, err := Update(testCtx(t), d, readCommitted, missingID, fare(1)); err == nil {
		t.Fatal("want not found")
	}
	if rows := outboxRowsOf(t, d, missingID); len(rows) != 0 {
		t.Errorf("got outbox %+v, want none", rows)
	}
}

func TestUpdateChangesEveryAllowedField(t *testing.T) {
	d := openDB(t)
	id := seedTrip(t, d, 3)
	fields := UpdateFields{TaxiType: ptr(2), PULocationID: ptr(7), FareAmount: ptr(1.25)}
	got, err := Update(testCtx(t), d, readCommitted, id, fields)
	if err != nil {
		t.Fatal(err)
	}
	if got.TaxiType != 2 || got.PULocationID != 7 || got.FareAmount != 1.25 ||
		got.PickupMonth != 3 || got.Version != 2 {
		t.Errorf("unexpected trip %+v", got)
	}
}

func TestUpdateOfAMissingTripIsNotFoundWithAndWithoutLock(t *testing.T) {
	d := openDB(t)
	for _, lock := range []bool{false, true} {
		opts := Options{Level: sql.LevelReadCommitted, Lock: lock, Role: config.RoleCentral}
		_, err := Update(testCtx(t), d, opts, missingID, fare(1))
		if !errors.Is(err, db.ErrNotFound) {
			t.Errorf("lock=%t: got %v, want not found", lock, err)
		}
	}
}

func TestEveryLevelAndLockCombinationUpdatesAndRaisesVersionByOne(t *testing.T) {
	d := openDB(t)
	levels := []sql.IsolationLevel{sql.LevelReadUncommitted, sql.LevelReadCommitted,
		sql.LevelRepeatableRead, sql.LevelSerializable}
	for n, opts := range combinations(levels) {
		id := seedTrip(t, d, int64(10+n))
		got, err := Update(testCtx(t), d, opts, id, fare(33))
		if err != nil || got.Version != 2 || got.FareAmount != 33 {
			t.Errorf("%+v: got %+v, %v", opts, got, err)
		}
	}
}

func combinations(levels []sql.IsolationLevel) []Options {
	var all []Options
	for _, level := range levels {
		all = append(all, Options{Level: level, Role: config.RoleCentral}, Options{Level: level, Lock: true, Role: config.RoleCentral})
	}
	return all
}

func TestInvalidOptionsReturnTheInvalidErrorBeforeAnyTransaction(t *testing.T) {
	cases := map[string]Options{
		"no level":      {},
		"unknown level": {Level: sql.IsolationLevel(99)},
		"snapshot":      {Level: sql.LevelSnapshot},
		"negative hold": {Level: sql.LevelReadCommitted, Hold: -time.Second},
		"hold over 10s": {Level: sql.LevelReadCommitted, Hold: MaxHold + time.Millisecond},
		"negative wait": {Level: sql.LevelReadCommitted, LockWait: -time.Second},
	}
	for name, opts := range cases {
		_, readErr := Read(context.Background(), nil, opts, 1)
		_, updateErr := Update(context.Background(), nil, opts, 1, fare(1))
		if !errors.Is(readErr, ErrInvalid) || !errors.Is(updateErr, ErrInvalid) {
			t.Errorf("%s: got %v and %v, want invalid", name, readErr, updateErr)
		}
	}
}

func TestHoldLimitsAreInclusive(t *testing.T) {
	for _, hold := range []time.Duration{0, MaxHold} {
		if err := checkOptions(Options{Level: sql.LevelReadCommitted, Hold: hold}); err != nil {
			t.Errorf("hold %v: %v", hold, err)
		}
	}
}

func TestBadTripIdAndEmptyUpdateAreInvalid(t *testing.T) {
	_, badID := Update(context.Background(), nil, readCommitted, 0, fare(1))
	_, empty := Update(context.Background(), nil, readCommitted, 1, UpdateFields{})
	if !errors.Is(badID, ErrInvalid) || !errors.Is(empty, ErrInvalid) {
		t.Errorf("got %v and %v, want invalid", badID, empty)
	}
}

func TestConcurrentUpdatesBothApplyAndTheSecondValueWins(t *testing.T) {
	d := openDB(t)
	levels := []sql.IsolationLevel{sql.LevelReadCommitted, sql.LevelRepeatableRead}
	for n, opts := range combinations(levels) {
		id := seedTrip(t, d, int64(30+n))
		first := opts
		first.Hold = time.Second
		firstErr, secondErr := updatePair(t, d, id, first, opts, 300*time.Millisecond)
		final := mustRead(t, d, id)
		if firstErr != nil || secondErr != nil || final.Version != 3 || final.FareAmount != 30 {
			t.Errorf("%+v: errors %v, %v; final %+v", opts, firstErr, secondErr, final)
		}
	}
}

func TestLockTimeoutIsAConflictAndTheFirstUpdateStillCommits(t *testing.T) {
	d := openDB(t)
	id := seedTrip(t, d, 50)
	first := Options{Level: sql.LevelReadCommitted, Lock: true, Hold: 3 * time.Second, Role: config.RoleCentral}
	second := Options{Level: sql.LevelReadCommitted, Lock: true, LockWait: time.Second, Role: config.RoleCentral}
	firstErr, secondErr := updatePair(t, d, id, first, second, 300*time.Millisecond)
	if firstErr != nil {
		t.Errorf("first update failed: %v", firstErr)
	}
	if !errors.Is(secondErr, ErrLockTimeout) || !IsConflict(secondErr) ||
		!strings.Contains(secondErr.Error(), "1205") {
		t.Errorf("second update: got %v, want a lock timeout conflict with error 1205", secondErr)
	}
	if final := mustRead(t, d, id); final.Version != 2 || final.FareAmount != 20 {
		t.Errorf("final %+v, want version 2 and fare 20", final)
	}
}

func TestDeadlockIsMappedToTheDeadlockConflict(t *testing.T) {
	d := openDB(t)
	a, b := seedTrip(t, d, 60), seedTrip(t, d, 61)
	errs := crossLock(t, d, a, b)
	victims := 0
	for _, err := range errs {
		if err == nil {
			continue
		}
		victims++
		err = classify(err)
		isDeadlock := errors.Is(err, ErrDeadlock) && IsConflict(err)
		if !isDeadlock || !strings.Contains(err.Error(), "1213") {
			t.Errorf("got %v, want a deadlock conflict with error 1213", err)
		}
	}
	if victims != 1 {
		t.Errorf("got %d deadlock victims, want 1: %v", victims, errs)
	}
}

func crossLock(t *testing.T, d *sql.DB, a, b int64) [2]error {
	t.Helper()
	var holding, wg sync.WaitGroup
	proceed := make(chan struct{})
	var errs [2]error
	lock := func(slot int, first, second int64) {
		defer wg.Done()
		errs[slot] = db.WithTx(testCtx(t), d, sql.LevelReadCommitted, func(tx *sql.Tx) error {
			if _, err := selectTrip(testCtx(t), tx, first, true); err != nil {
				return err
			}
			holding.Done()
			<-proceed
			_, err := selectTrip(testCtx(t), tx, second, true)
			return err
		})
	}
	holding.Add(2)
	wg.Add(2)
	go lock(0, a, b)
	go lock(1, b, a)
	holding.Wait()
	close(proceed)
	wg.Wait()
	return errs
}

func TestCancelledContextStopsTheHoldAndRollsBack(t *testing.T) {
	d := openDB(t)
	id := seedTrip(t, d, 70)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	opts := Options{Level: sql.LevelReadCommitted, Hold: 5 * time.Second, Role: config.RoleCentral}
	_, err := Update(ctx, d, opts, id, fare(99))
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(started) > 3*time.Second {
		t.Errorf("got %v after %v, want a quick deadline error", err, time.Since(started))
	}
	if final := mustRead(t, d, id); final.Version != 1 || final.FareAmount != 10 {
		t.Errorf("final %+v, want the row unchanged", final)
	}
}

func TestClassifyPassesNilAndUnrelatedErrorsThrough(t *testing.T) {
	other := errors.New("boom")
	if classify(nil) != nil || classify(other) != other {
		t.Error("classify must pass nil and unrelated errors through")
	}
}

func deleteTrip(t *testing.T, d *sql.DB, id int64) (int, error) {
	t.Helper()
	return Delete(testCtx(t), d, readCommitted, id)
}

func TestDeleteSetsTheFlagRaisesVersionAndHidesTheTripFromEveryRead(t *testing.T) {
	d := openDB(t)
	id := seedTrip(t, d, 100)
	t.Cleanup(func() { d.Exec(`DELETE FROM replication_log WHERE trip_id = ?`, id) })
	version, err := deleteTrip(t, d, id)
	if err != nil || version != 2 {
		t.Fatalf("got version %d, %v, want 2", version, err)
	}
	var deleted, stored int
	if err := d.QueryRow(`SELECT deleted, version FROM trips WHERE trip_id = ?`, id).
		Scan(&deleted, &stored); err != nil || deleted != 1 || stored != 2 {
		t.Errorf("row kept? deleted=%d version=%d err=%v, want the row kept with deleted=1", deleted, stored, err)
	}
	if _, err := Read(testCtx(t), d, readCommitted, id); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("read of a deleted trip: %v, want not found", err)
	}
	if _, err := db.GetTrip(testCtx(t), d, id); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("GetTrip of a deleted trip: %v, want not found", err)
	}
	listed, err := db.ListTrips(testCtx(t), d, 10, 0, fmt.Sprint(id))
	if err != nil || len(listed) != 0 {
		t.Errorf("ListTrips found %+v, %v, want nothing", listed, err)
	}
}

func TestDeleteOfADeletedOrMissingTripIsNotFoundWithAndWithoutLock(t *testing.T) {
	d := openDB(t)
	id := seedTrip(t, d, 101)
	t.Cleanup(func() { d.Exec(`DELETE FROM replication_log WHERE trip_id = ?`, id) })
	if _, err := deleteTrip(t, d, id); err != nil {
		t.Fatal(err)
	}
	for _, lock := range []bool{false, true} {
		opts := Options{Level: sql.LevelReadCommitted, Lock: lock, Role: config.RoleCentral}
		if _, err := Delete(testCtx(t), d, opts, id); !errors.Is(err, db.ErrNotFound) {
			t.Errorf("lock=%v second delete: %v, want not found", lock, err)
		}
		if _, err := Delete(testCtx(t), d, opts, missingID); !errors.Is(err, db.ErrNotFound) {
			t.Errorf("lock=%v delete of a missing trip: %v, want not found", lock, err)
		}
		if _, err := Update(testCtx(t), d, opts, id, fare(5)); !errors.Is(err, db.ErrNotFound) {
			t.Errorf("lock=%v update of a deleted trip: %v, want not found", lock, err)
		}
	}
	if rows := outboxRowsOf(t, d, id); len(rows) != 1 || rows[0].Op != "DELETE" {
		t.Errorf("outbox %+v, want exactly one DELETE row (failed calls queue nothing)", rows)
	}
}

func TestDeleteQueuesOnePendingDeleteRowWithTheNewVersion(t *testing.T) {
	d := openDB(t)
	id := seedTrip(t, d, 102)
	t.Cleanup(func() { d.Exec(`DELETE FROM replication_log WHERE trip_id = ?`, id) })
	if _, err := deleteTrip(t, d, id); err != nil {
		t.Fatal(err)
	}
	rows := outboxRowsOf(t, d, id)
	if len(rows) != 1 || rows[0].Op != "DELETE" || rows[0].Status != "PENDING" ||
		rows[0].Target != config.RoleFrag2 {
		t.Fatalf("got outbox %+v, want one PENDING DELETE row for %s", rows, config.RoleFrag2)
	}
	var queued Trip
	if err := json.Unmarshal([]byte(rows[0].Payload), &queued); err != nil || queued.Version != 2 {
		t.Errorf("payload %+v (%v), want version 2", queued, err)
	}
}

func resetIDCache() {
	idMu.Lock()
	defer idMu.Unlock()
	nextIDs = map[string]int64{}
}

func insertAs(t *testing.T, d *sql.DB, role string, month time.Month) Trip {
	t.Helper()
	trip := Trip{
		TaxiType: 1, PULocationID: 7, FareAmount: 5,
		PickupDatetime: time.Date(2025, month, 5, 10, 0, 0, 0, time.UTC),
	}
	got, err := Insert(testCtx(t), d, Options{Level: sql.LevelReadCommitted, Role: role}, trip)
	if err != nil {
		t.Fatalf("insert as %s: %v", role, err)
	}
	t.Cleanup(func() {
		d.Exec(`DELETE FROM trips WHERE trip_id = ?`, got.TripID)
		d.Exec(`DELETE FROM replication_log WHERE trip_id = ?`, got.TripID)
	})
	return got
}

func TestEachNodeInsertsIntoItsOwnIDRangeAndStaysThereAfterARestart(t *testing.T) {
	d := openDB(t)
	resetIDCache()
	t.Cleanup(resetIDCache)

	cases := []struct {
		role  string
		month time.Month
	}{{config.RoleCentral, 3}, {config.RoleFrag2, 3}, {config.RoleFrag3, 9}}
	for _, c := range cases {
		start, end, err := nodeIDRange(c.role)
		if err != nil {
			t.Fatal(err)
		}
		first, second := insertAs(t, d, c.role, c.month), insertAs(t, d, c.role, c.month)
		if first.TripID < start || second.TripID >= end || second.TripID != first.TripID+1 {
			t.Errorf("%s got %d then %d, want consecutive IDs in [%d, %d)",
				c.role, first.TripID, second.TripID, start, end)
		}
	}

	otherStart, _, _ := nodeIDRange(config.RoleFrag3)
	_, err := d.Exec(`REPLACE INTO trips (trip_id, taxi_type, pickup_datetime, pu_location_id,
		fare_amount, pickup_month) VALUES (?, 1, '2025-03-04 08:30:00', 161, 10.00, 3)`, otherStart+5)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Exec(`DELETE FROM trips WHERE trip_id = ?`, otherStart+5) })
	resetIDCache()
	start, end, _ := nodeIDRange(config.RoleCentral)
	if got := insertAs(t, d, config.RoleCentral, 3); got.TripID < start || got.TripID >= end {
		t.Errorf("after a restart central got %d, want an ID in [%d, %d)", got.TripID, start, end)
	}
}

func TestUnknownRoleHasNoIDRange(t *testing.T) {
	if _, _, err := nodeIDRange("nope"); err == nil {
		t.Error("want an error for an unknown role")
	}
}
