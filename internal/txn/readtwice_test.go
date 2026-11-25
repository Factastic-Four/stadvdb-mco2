package txn

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"stadvdb-mco2/internal/db"
)

// readTwiceAroundAnUpdate updates the fare while the reader holds between its two reads.
func readTwiceAroundAnUpdate(t *testing.T, level sql.IsolationLevel, offset int64) ([]Trip, time.Duration) {
	t.Helper()
	database := openDB(t)
	id := seedTrip(t, database, offset)
	cleanOutbox(t, database, id)
	done := make(chan []Trip, 1)
	go func() {
		reads, err := ReadTwice(testCtx(t), database, Options{Level: level, Hold: 800 * time.Millisecond}, id)
		if err != nil {
			t.Errorf("read twice: %v", err)
		}
		done <- reads
	}()
	time.Sleep(250 * time.Millisecond)
	started := time.Now()
	if _, err := Update(testCtx(t), database, readCommitted, id, fare(55)); err != nil {
		t.Fatalf("update: %v", err)
	}
	waited := time.Since(started)
	return <-done, waited
}

func TestGivenAWriteBetweenTheReads_WhenAtReadCommitted_ThenTheSecondReadSeesIt(t *testing.T) {
	reads, _ := readTwiceAroundAnUpdate(t, sql.LevelReadCommitted, 240)
	if len(reads) != 2 || reads[0].FareAmount != 10 || reads[1].FareAmount != 55 {
		t.Errorf("got %+v, want fare 10 then 55", reads)
	}
}

func TestGivenAWriteBetweenTheReads_WhenAtRepeatableRead_ThenBothReadsAreEqual(t *testing.T) {
	reads, waited := readTwiceAroundAnUpdate(t, sql.LevelRepeatableRead, 241)
	if len(reads) != 2 || reads[0] != reads[1] || reads[1].FareAmount != 10 || waited > 400*time.Millisecond {
		t.Errorf("got %+v after the writer took %v, want equal reads and a writer that did not wait", reads, waited)
	}
}

func TestGivenAWriteBetweenTheReads_WhenAtSerializable_ThenTheWriterWaitsAndReadsAreEqual(t *testing.T) {
	reads, waited := readTwiceAroundAnUpdate(t, sql.LevelSerializable, 242)
	if len(reads) != 2 || reads[0] != reads[1] || waited < 400*time.Millisecond {
		t.Errorf("got %+v after the writer took %v, want equal reads and a waiting writer", reads, waited)
	}
}

func TestGivenAMissingTrip_WhenReadingTwice_ThenNotFound(t *testing.T) {
	_, err := ReadTwice(testCtx(t), openDB(t), readCommitted, missingID)
	if !errors.Is(err, db.ErrNotFound) {
		t.Errorf("got %v, want not found", err)
	}
}
