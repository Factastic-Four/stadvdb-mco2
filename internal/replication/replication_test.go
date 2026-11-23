package replication_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/replication"
	"stadvdb-mco2/internal/testdb"
)

const seededTripID int64 = 1001

const testTimeoutSeconds = 15

var errForcedFailure = errors.New("forced failure after enqueue")

type outboxRow struct {
	LogID      int64
	TripID     int64
	Op         string
	Payload    []byte
	TargetNode string
	Status     string
	Attempts   int
	SentAt     sql.NullTime
}

func openCleanDB(t *testing.T, schema string) *sql.DB {
	t.Helper()
	database := testdb.Open(t, schema)
	clearOutbox := func() {
		if _, err := database.Exec(`DELETE FROM replication_log`); err != nil {
			t.Errorf("clear replication_log: %v", err)
		}
	}
	clearOutbox()
	t.Cleanup(clearOutbox)
	return database
}

func contextWithTimeout(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testTimeoutSeconds*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func outboxRowsFor(t *testing.T, database *sql.DB, tripID int64) []outboxRow {
	t.Helper()
	result, err := database.QueryContext(contextWithTimeout(t),
		`SELECT log_id, trip_id, op, payload, target_node, status, attempts, sent_at
		   FROM replication_log WHERE trip_id = ? ORDER BY log_id`, tripID)
	if err != nil {
		t.Fatalf("query replication_log: %v", err)
	}
	defer result.Close()

	var outboxRows []outboxRow
	for result.Next() {
		var current outboxRow
		if err := result.Scan(&current.LogID, &current.TripID, &current.Op, &current.Payload,
			&current.TargetNode, &current.Status, &current.Attempts, &current.SentAt); err != nil {
			t.Fatalf("scan replication_log: %v", err)
		}
		outboxRows = append(outboxRows, current)
	}
	if err := result.Err(); err != nil {
		t.Fatalf("iterate replication_log: %v", err)
	}
	return outboxRows
}

func fareOf(t *testing.T, database *sql.DB, tripID int64) float64 {
	t.Helper()
	trip, err := db.GetTrip(contextWithTimeout(t), database, tripID)
	if err != nil {
		t.Fatalf("GetTrip(%d): %v", tripID, err)
	}
	return trip.FareAmount
}

func pendingCountOf(t *testing.T, database *sql.DB) int64 {
	t.Helper()
	pendingCount, err := replication.PendingCount(contextWithTimeout(t), database)
	if err != nil {
		t.Fatalf("PendingCount: %v", err)
	}
	return pendingCount
}

func updateFare(ctx context.Context, tx *sql.Tx, tripID int64, fare float64) error {
	_, err := tx.ExecContext(ctx,
		`UPDATE trips SET fare_amount = ?, version = version + 1 WHERE trip_id = ?`, fare, tripID)
	return err
}

func newUpdateEntry(t *testing.T, targetNode string, fare float64) replication.Entry {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"fare_amount": fare})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return replication.Entry{
		TripID:     seededTripID,
		Op:         "UPDATE",
		Payload:    payload,
		TargetNode: targetNode,
	}
}

// AC: an update creates one PENDING row for the other copy.
func TestGivenUpdateInTransaction_WhenCommitted_ThenOnePendingRowForOtherCopy(t *testing.T) {
	database := openCleanDB(t, "repl_enqueue_pending")
	testdb.SeedTrip(t, database, seededTripID)
	ctx := contextWithTimeout(t)

	const newFare = 99.50
	entry := newUpdateEntry(t, config.RoleCentral, newFare)

	err := db.WithTx(ctx, database, sql.LevelReadCommitted, func(tx *sql.Tx) error {
		if err := updateFare(ctx, tx, seededTripID, newFare); err != nil {
			return err
		}
		return replication.Enqueue(ctx, tx, entry)
	})
	if err != nil {
		t.Fatalf("write transaction: %v", err)
	}

	outboxRows := outboxRowsFor(t, database, seededTripID)
	if len(outboxRows) != 1 {
		t.Fatalf("got %d outbox rows, want exactly 1: %+v", len(outboxRows), outboxRows)
	}
	got := outboxRows[0]
	if got.Status != "PENDING" {
		t.Errorf("status = %q, want PENDING", got.Status)
	}
	if got.Op != "UPDATE" {
		t.Errorf("op = %q, want UPDATE", got.Op)
	}
	if got.TargetNode != config.RoleCentral {
		t.Errorf("target_node = %q, want %q", got.TargetNode, config.RoleCentral)
	}
	if got.TripID != seededTripID {
		t.Errorf("trip_id = %d, want %d", got.TripID, seededTripID)
	}
	if got.Attempts != 0 {
		t.Errorf("attempts = %d, want 0", got.Attempts)
	}
	if got.SentAt.Valid {
		t.Errorf("sent_at = %v, want NULL for a PENDING row", got.SentAt.Time)
	}

	var payload map[string]any
	if err := json.Unmarshal(got.Payload, &payload); err != nil {
		t.Fatalf("payload is not valid JSON (%q): %v", got.Payload, err)
	}
	if payload["fare_amount"] != newFare {
		t.Errorf("payload fare_amount = %v, want %v", payload["fare_amount"], newFare)
	}

	if pendingCount := pendingCountOf(t, database); pendingCount != 1 {
		t.Errorf("PendingCount = %d, want 1", pendingCount)
	}
}

// AC: an update creates one PENDING row for the other copy (fragment targets).
func TestGivenEnqueueForEachFragment_WhenCommitted_ThenEachRowTargetsItsFragment(t *testing.T) {
	database := openCleanDB(t, "repl_enqueue_fragment")
	testdb.SeedTrip(t, database, seededTripID)
	ctx := contextWithTimeout(t)

	for _, targetNode := range []string{config.RoleFrag2, config.RoleFrag3} {
		err := db.WithTx(ctx, database, sql.LevelReadCommitted, func(tx *sql.Tx) error {
			return replication.Enqueue(ctx, tx, newUpdateEntry(t, targetNode, 10))
		})
		if err != nil {
			t.Fatalf("enqueue for %s: %v", targetNode, err)
		}
	}

	outboxRows := outboxRowsFor(t, database, seededTripID)
	if len(outboxRows) != 2 {
		t.Fatalf("got %d outbox rows, want 2 (one per enqueue)", len(outboxRows))
	}
	if outboxRows[0].TargetNode != config.RoleFrag2 || outboxRows[1].TargetNode != config.RoleFrag3 {
		t.Errorf("targets = [%s %s], want [%s %s]",
			outboxRows[0].TargetNode, outboxRows[1].TargetNode, config.RoleFrag2, config.RoleFrag3)
	}
}

// AC: row and change commit or roll back together (commit).
func TestGivenEnqueueAndUpdate_WhenTransactionCommits_ThenRowAndChangeBothVisible(t *testing.T) {
	database := openCleanDB(t, "repl_commit_together")
	testdb.SeedTrip(t, database, seededTripID)
	ctx := contextWithTimeout(t)

	const newFare = 55.25
	if fareBefore := fareOf(t, database, seededTripID); fareBefore == newFare {
		t.Fatalf("seed fare already equals %v; pick a different test value", newFare)
	}

	err := db.WithTx(ctx, database, sql.LevelReadCommitted, func(tx *sql.Tx) error {
		if err := updateFare(ctx, tx, seededTripID, newFare); err != nil {
			return err
		}
		return replication.Enqueue(ctx, tx, newUpdateEntry(t, config.RoleCentral, newFare))
	})
	if err != nil {
		t.Fatalf("write transaction: %v", err)
	}

	if fareAfter := fareOf(t, database, seededTripID); fareAfter != newFare {
		t.Errorf("committed fare = %v, want %v", fareAfter, newFare)
	}
	if outboxRows := outboxRowsFor(t, database, seededTripID); len(outboxRows) != 1 {
		t.Errorf("committed outbox rows = %d, want 1", len(outboxRows))
	}
}

// AC: row and change commit or roll back together (rollback).
func TestGivenEnqueueAndUpdate_WhenTransactionFailsAfterEnqueue_ThenRowAndChangeBothRolledBack(t *testing.T) {
	database := openCleanDB(t, "repl_rollback_together")
	testdb.SeedTrip(t, database, seededTripID)
	ctx := contextWithTimeout(t)

	fareBefore := fareOf(t, database, seededTripID)
	const newFare = 77.77

	err := db.WithTx(ctx, database, sql.LevelReadCommitted, func(tx *sql.Tx) error {
		if err := updateFare(ctx, tx, seededTripID, newFare); err != nil {
			return err
		}
		if err := replication.Enqueue(ctx, tx, newUpdateEntry(t, config.RoleCentral, newFare)); err != nil {
			return err
		}
		return errForcedFailure
	})
	if !errors.Is(err, errForcedFailure) {
		t.Fatalf("WithTx error = %v, want errForcedFailure", err)
	}

	if fareAfter := fareOf(t, database, seededTripID); fareAfter != fareBefore {
		t.Errorf("fare after rollback = %v, want unchanged %v", fareAfter, fareBefore)
	}
	if outboxRows := outboxRowsFor(t, database, seededTripID); len(outboxRows) != 0 {
		t.Errorf("outbox rows after rollback = %d, want 0: %+v", len(outboxRows), outboxRows)
	}
	if pendingCount := pendingCountOf(t, database); pendingCount != 0 {
		t.Errorf("PendingCount after rollback = %d, want 0", pendingCount)
	}
}

// AC: row and change commit or roll back together (the row lives in the
// caller's transaction, not in a separate autocommit write).
func TestGivenEnqueuedRowInOpenTransaction_WhenReadFromOtherSession_ThenHiddenUntilCommitAndGoneAfterRollback(t *testing.T) {
	database := openCleanDB(t, "repl_caller_tx")
	testdb.SeedTrip(t, database, seededTripID)
	ctx := contextWithTimeout(t)

	tx, err := database.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit/Rollback

	if err := replication.Enqueue(ctx, tx, newUpdateEntry(t, config.RoleCentral, 12)); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	var rowsInsideTransaction int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM replication_log WHERE trip_id = ?`, seededTripID).Scan(&rowsInsideTransaction); err != nil {
		t.Fatalf("count inside transaction: %v", err)
	}
	if rowsInsideTransaction != 1 {
		t.Errorf("rows visible inside transaction = %d, want 1", rowsInsideTransaction)
	}

	if outboxRows := outboxRowsFor(t, database, seededTripID); len(outboxRows) != 0 {
		t.Fatalf("outbox row leaked before commit: %+v", outboxRows)
	}
	if pendingCount := pendingCountOf(t, database); pendingCount != 0 {
		t.Fatalf("PendingCount before commit = %d, want 0", pendingCount)
	}

	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if outboxRows := outboxRowsFor(t, database, seededTripID); len(outboxRows) != 0 {
		t.Errorf("outbox row survived rollback: %+v", outboxRows)
	}
}

// AC: row and change commit or roll back together (a failed enqueue must
// reach the caller so the write is aborted instead of committed without a row).
func TestGivenCancelledContext_WhenEnqueueing_ThenErrorLetsCallerRollBack(t *testing.T) {
	database := openCleanDB(t, "repl_enqueue_error")
	testdb.SeedTrip(t, database, seededTripID)
	ctx := contextWithTimeout(t)

	fareBefore := fareOf(t, database, seededTripID)

	err := db.WithTx(ctx, database, sql.LevelReadCommitted, func(tx *sql.Tx) error {
		if err := updateFare(ctx, tx, seededTripID, 1.23); err != nil {
			return err
		}
		cancelledContext, cancel := context.WithCancel(ctx)
		cancel()
		return replication.Enqueue(cancelledContext, tx, newUpdateEntry(t, config.RoleCentral, 1.23))
	})
	if err == nil {
		t.Fatal("expected an error from Enqueue with a cancelled context, got nil")
	}

	if fareAfter := fareOf(t, database, seededTripID); fareAfter != fareBefore {
		t.Errorf("fare = %v after failed enqueue, want unchanged %v", fareAfter, fareBefore)
	}
	if outboxRows := outboxRowsFor(t, database, seededTripID); len(outboxRows) != 0 {
		t.Errorf("outbox rows = %d after failed enqueue, want 0", len(outboxRows))
	}
}
