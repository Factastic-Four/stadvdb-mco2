package txn

import (
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
)

func delta(amount float64) UpdateFields { return UpdateFields{FareDelta: &amount} }

func addTogether(t *testing.T, d *sql.DB, id int64, opts Options) {
	t.Helper()
	var wg sync.WaitGroup
	for _, amount := range []float64{5, 7} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := Update(testCtx(t), d, opts, id, delta(amount)); err != nil {
				t.Errorf("add %v: %v", amount, err)
			}
		}()
	}
	wg.Wait()
}

func TestDeltaWithAndWithoutTheLock(t *testing.T) {
	d := openDB(t)
	offset := int64(200)
	for _, level := range []sql.IsolationLevel{sql.LevelReadCommitted, sql.LevelRepeatableRead} {
		for _, lock := range []bool{true, false} {
			offset++
			id := seedTrip(t, d, offset)
			t.Cleanup(func() { d.Exec(`DELETE FROM replication_log WHERE trip_id = ?`, id) })
			opts := Options{Level: level, Lock: lock, Hold: time.Second, Role: config.RoleCentral}
			addTogether(t, d, id, opts)
			final := mustRead(t, d, id)
			kept := final.FareAmount == 22
			lost := final.FareAmount == 15 || final.FareAmount == 17
			if final.Version != 3 || (lock && !kept) || (!lock && !lost) {
				t.Errorf("%v lock=%t: fare %v version %d", level, lock,
					final.FareAmount, final.Version)
			}
		}
	}
}

func TestDeltaHoldsOnceBetweenTheReadAndTheWrite(t *testing.T) {
	d := openDB(t)
	id := seedTrip(t, d, 210)
	t.Cleanup(func() { d.Exec(`DELETE FROM replication_log WHERE trip_id = ?`, id) })
	opts := Options{Level: sql.LevelReadCommitted, Hold: time.Second, Role: config.RoleCentral}
	started := time.Now()
	got, err := Update(testCtx(t), d, opts, id, delta(-2.5))
	elapsed := time.Since(started)
	if err != nil || got.FareAmount != 7.5 || got.Version != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if elapsed < time.Second || elapsed >= 2*time.Second {
		t.Errorf("took %v, want one hold of 1 s", elapsed)
	}
}

func TestDeltaOutOfRangeOrOnAMissingTripChangesNothing(t *testing.T) {
	d := openDB(t)
	id := seedTrip(t, d, 211)
	opts := Options{Level: sql.LevelReadCommitted, Lock: true, Role: config.RoleCentral}
	for _, amount := range []float64{-10.01, MaxFare} {
		if _, err := Update(testCtx(t), d, opts, id, delta(amount)); !errors.Is(err, ErrInvalid) {
			t.Errorf("delta %v: got %v, want invalid", amount, err)
		}
	}
	if final := mustRead(t, d, id); final.FareAmount != 10 || final.Version != 1 {
		t.Errorf("the row changed: %+v", final)
	}
	if _, err := Update(testCtx(t), d, opts, missingID, delta(1)); !errors.Is(err, db.ErrNotFound) {
		t.Errorf("missing trip: got %v", err)
	}
}

func TestBothFareFieldsAreInvalid(t *testing.T) {
	fields := UpdateFields{FareAmount: ptr(1.0), FareDelta: ptr(1.0)}
	if err := fields.check(); !errors.Is(err, ErrInvalid) {
		t.Errorf("got %v, want invalid", err)
	}
}
