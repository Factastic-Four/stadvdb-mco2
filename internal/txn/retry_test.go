package txn

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
)

var (
	errDeadlock    = &mysql.MySQLError{Number: 1213, Message: "Deadlock found"}
	errLockTimeout = &mysql.MySQLError{Number: 1205, Message: "Lock wait timeout exceeded"}
)

func TestGivenAttemptOutcomes_WhenRetrying_ThenOnlyARolledBackDeadlockIsRepeatedOnce(t *testing.T) {
	failedRollback := errors.Join(errDeadlock, fmt.Errorf("%w: %w", db.ErrRollback, errors.New("gone")))
	cases := []struct {
		name         string
		retry        bool
		outcomes     []error
		wantAttempts int
		wantRetries  int
		wantUndos    int
		wantErr      error
	}{
		{"success", true, []error{nil}, 1, 0, 0, nil},
		{"deadlock then success", true, []error{errDeadlock, nil}, 2, 1, 1, nil},
		{"two deadlocks", true, []error{errDeadlock, errDeadlock}, 2, 1, 2, errDeadlock},
		{"retry off", false, []error{errDeadlock}, 1, 0, 1, errDeadlock},
		{"lock wait timeout is not retried", true, []error{errLockTimeout}, 1, 0, 0, errLockTimeout},
		{"deadlock with a failed rollback is not retried", true, []error{failedRollback}, 1, 0, 0, errDeadlock},
		{"wrapped deadlock is still found", true, []error{fmt.Errorf("insert: %w", errDeadlock), nil}, 2, 1, 1, nil},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			attempts, undos, retries := 0, 0, 0
			opts := Options{RetryDeadlock: testCase.retry, Retries: &retries}

			err := RetryOnDeadlock(opts, func() error {
				attempts++
				return testCase.outcomes[attempts-1]
			}, func() { undos++ })

			if attempts != testCase.wantAttempts || retries != testCase.wantRetries || undos != testCase.wantUndos {
				t.Errorf("attempts %d retries %d undos %d, want %d, %d, %d",
					attempts, retries, undos, testCase.wantAttempts, testCase.wantRetries, testCase.wantUndos)
			}
			if !errors.Is(err, testCase.wantErr) {
				t.Errorf("got %v, want %v", err, testCase.wantErr)
			}
		})
	}
}

// deadlockTimes makes the next count attempts of any write fail after all their writes.
func deadlockTimes(t *testing.T, count int) {
	t.Helper()
	injectFault = func(string) error {
		if count == 0 {
			return nil
		}
		count--
		return errDeadlock
	}
	t.Cleanup(func() { injectFault = nil })
}

func retrying(retries *int) Options {
	return Options{Level: sql.LevelReadCommitted, Role: config.RoleCentral, Lock: true,
		RetryDeadlock: true, Retries: retries}
}

func cleanOutbox(t *testing.T, database *sql.DB, tripID int64) {
	t.Helper()
	database.Exec(`DELETE FROM replication_log WHERE trip_id = ?`, tripID)
	t.Cleanup(func() { database.Exec(`DELETE FROM replication_log WHERE trip_id = ?`, tripID) })
}

func TestGivenOneDeadlock_WhenUpdatingFareOrDelta_ThenAppliedOnceWithOneOutboxRow(t *testing.T) {
	delta := 5.0
	cases := map[string]UpdateFields{"fare_amount": fare(15), "fare_delta": {FareDelta: &delta}}
	offset := int64(200)
	for name, fields := range cases {
		offset++
		t.Run(name, func(t *testing.T) {
			database := openDB(t)
			id := seedTrip(t, database, offset)
			cleanOutbox(t, database, id)
			deadlockTimes(t, 1)
			retries := 0

			got, err := Update(testCtx(t), database, retrying(&retries), id, fields)

			if err != nil || retries != 1 || got.Version != 2 || got.FareAmount != 15 {
				t.Fatalf("got %+v, retries %d, %v; want version 2 and fare 15 after one retry", got, retries, err)
			}
			if rows := outboxRowsOf(t, database, id); len(rows) != 1 {
				t.Errorf("outbox %+v, want exactly one row", rows)
			}
		})
	}
}

func TestGivenOneDeadlock_WhenDeleting_ThenDeletedOnceWithOneOutboxRow(t *testing.T) {
	database := openDB(t)
	id := seedTrip(t, database, 210)
	cleanOutbox(t, database, id)
	deadlockTimes(t, 1)
	retries := 0

	version, err := Delete(testCtx(t), database, retrying(&retries), id)

	if err != nil || version != 2 || retries != 1 {
		t.Fatalf("got version %d, retries %d, %v; want version 2 after one retry", version, retries, err)
	}
	if rows := outboxRowsOf(t, database, id); len(rows) != 1 || rows[0].Op != "DELETE" {
		t.Errorf("outbox %+v, want one DELETE row", rows)
	}
}

func newTripForInsert() Trip {
	return Trip{TaxiType: 1, PULocationID: 7, FareAmount: 5,
		PickupDatetime: time.Date(2025, 3, 5, 10, 0, 0, 0, time.UTC)}
}

func insertAndClean(t *testing.T, database *sql.DB, opts Options) Trip {
	t.Helper()
	created, err := Insert(testCtx(t), database, opts, newTripForInsert())
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	t.Cleanup(func() {
		database.Exec(`DELETE FROM trips WHERE trip_id = ?`, created.TripID)
		database.Exec(`DELETE FROM replication_log WHERE trip_id = ?`, created.TripID)
	})
	return created
}

func TestGivenOneDeadlock_WhenInserting_ThenNoIDIsLostAndOneOutboxRowIsQueued(t *testing.T) {
	database := openDB(t)
	resetIDCache()
	t.Cleanup(resetIDCache)
	retries := 0
	before := insertAndClean(t, database, retrying(&retries))
	deadlockTimes(t, 1)

	after := insertAndClean(t, database, retrying(&retries))

	if retries != 1 || after.TripID != before.TripID+1 {
		t.Errorf("ids %d then %d with %d retries, want consecutive ids and one retry",
			before.TripID, after.TripID, retries)
	}
	if rows := outboxRowsOf(t, database, after.TripID); len(rows) != 1 || rows[0].Op != "INSERT" {
		t.Errorf("outbox %+v, want one INSERT row", rows)
	}
}

func TestGivenTwoDeadlocks_WhenInserting_ThenNothingSurvivesAndTheIDIsFreeAgain(t *testing.T) {
	database := openDB(t)
	resetIDCache()
	t.Cleanup(resetIDCache)
	retries := 0
	before := insertAndClean(t, database, retrying(&retries))
	deadlockTimes(t, 2)

	_, err := Insert(testCtx(t), database, retrying(&retries), newTripForInsert())

	if !errors.Is(err, ErrDeadlock) || retries != 1 {
		t.Fatalf("got %v with %d retries, want a deadlock after one retry", err, retries)
	}
	if rows := outboxRowsOf(t, database, before.TripID+1); len(rows) != 0 {
		t.Errorf("outbox rows survived the rollback: %+v", rows)
	}
	if _, err := Read(testCtx(t), database, readCommitted, before.TripID+1); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("the rolled back row is readable: %v", err)
	}
	if after := insertAndClean(t, database, retrying(&retries)); after.TripID != before.TripID+1 {
		t.Errorf("next id %d, want %d to be free again", after.TripID, before.TripID+1)
	}
}

func TestGivenALaterIDWasHandedOut_WhenReleasing_ThenTheCounterIsNotMovedBack(t *testing.T) {
	resetIDCache()
	t.Cleanup(resetIDCache)
	nextIDs[config.RoleCentral] = 12

	releaseID(config.RoleCentral, 10)
	unchanged := nextIDs[config.RoleCentral]
	releaseID(config.RoleCentral, 11)

	if unchanged != 12 || nextIDs[config.RoleCentral] != 11 {
		t.Errorf("got %d then %d, want 12 then 11", unchanged, nextIDs[config.RoleCentral])
	}
}

func TestGivenAnUpdateWithAHold_WhenTheFirstTryDeadlocks_ThenTheHoldHappensOnlyOnce(t *testing.T) {
	database := openDB(t)
	id := seedTrip(t, database, 220)
	cleanOutbox(t, database, id)
	deadlockTimes(t, 1)
	retries := 0
	opts := retrying(&retries)
	opts.Hold = time.Second
	started := time.Now()

	_, err := Update(testCtx(t), database, opts, id, fare(25))

	elapsed := time.Since(started)
	if err != nil || retries != 1 || elapsed < time.Second || elapsed >= 2*time.Second {
		t.Errorf("took %v with %d retries, %v; want one retry and one hold", elapsed, retries, err)
	}
}

func racingDeltas(t *testing.T, database *sql.DB, id int64, retry bool, retries []int) []error {
	t.Helper()
	delta := 5.0
	failures := make([]error, len(retries))
	var writers sync.WaitGroup
	for index := range retries {
		writers.Add(1)
		go func() {
			defer writers.Done()
			opts := Options{Level: sql.LevelSerializable, Role: config.RoleCentral, Hold: 500 * time.Millisecond,
				RetryDeadlock: retry, Retries: &retries[index]}
			_, failures[index] = Update(context.Background(), database, opts, id, UpdateFields{FareDelta: &delta})
		}()
	}
	writers.Wait()
	return failures
}

func TestGivenARealDeadlock_WhenRetryIsOn_ThenBothDeltasApplyExactlyOnce(t *testing.T) {
	database := openDB(t)
	id := seedTrip(t, database, 230)
	cleanOutbox(t, database, id)
	retries := []int{0, 0}

	failures := racingDeltas(t, database, id, true, retries)

	final := mustRead(t, database, id)
	if err := errors.Join(failures...); err != nil || retries[0]+retries[1] != 1 {
		t.Fatalf("errors %v, retries %v, want both to succeed with one retry", err, retries)
	}
	if final.Version != 3 || final.FareAmount != 20 || len(outboxRowsOf(t, database, id)) != 2 {
		t.Errorf("final %+v, want version 3, fare 20 and two outbox rows", final)
	}
}

func TestGivenARealDeadlock_WhenRetryIsOff_ThenOneWriterGetsItAndNothingOfItSurvives(t *testing.T) {
	database := openDB(t)
	id := seedTrip(t, database, 231)
	cleanOutbox(t, database, id)
	retries := []int{0, 0}

	failures := racingDeltas(t, database, id, false, retries)

	deadlocks := 0
	for _, err := range failures {
		if errors.Is(err, ErrDeadlock) {
			deadlocks++
		}
	}
	final := mustRead(t, database, id)
	if deadlocks != 1 || retries[0]+retries[1] != 0 {
		t.Fatalf("errors %v, retries %v, want one deadlock and no retry", failures, retries)
	}
	if final.Version != 2 || final.FareAmount != 15 || len(outboxRowsOf(t, database, id)) != 1 {
		t.Errorf("final %+v, want only the winner's write and one outbox row", final)
	}
}
