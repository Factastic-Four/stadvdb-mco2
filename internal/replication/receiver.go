package replication

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/fragment"
	"stadvdb-mco2/internal/sample"
)

const (
	maxReplicateBodyBytes   = 1 << 20
	receiverLockWaitSeconds = 5

	selectLocalForUpdate = `
		SELECT trip_id, taxi_type, pickup_datetime, pu_location_id,
		       fare_amount, pickup_month, version, updated_at, deleted
		FROM trips
		WHERE trip_id = ?
		FOR UPDATE
	`
	insertReplicatedTrip = `
		INSERT INTO trips (
			trip_id, taxi_type, pickup_datetime, pu_location_id,
			fare_amount, pickup_month, version, updated_at, deleted
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`
	updateReplicatedTrip = `
		UPDATE trips
		SET taxi_type = ?, pickup_datetime = ?, pu_location_id = ?,
		    fare_amount = ?, pickup_month = ?, version = ?, updated_at = ?, deleted = ?
		WHERE trip_id = ?
	`
	insertConflictLog = `
		INSERT IGNORE INTO conflict_log (
			trip_id, version, source_node, winner_node, local_payload, incoming_payload
		) VALUES (?, ?, ?, ?, ?, ?)
	`
)

// Receiver handles POST /internal/replicate on the node that receives a change.
type Receiver struct {
	DB     *sql.DB
	Role   string
	Events *eventlog.Log
}

type localTrip struct {
	TripPayload
	Deleted int
}

// outcome is what the receiver does with an incoming change for a row it already holds.
type outcome int

const (
	skipOlder outcome = iota
	skipIdentical
	applyNewer
	keepLocalAndLogConflict
	applyCentralWinner
)

// decide implements the conflict rule of ALGORITHMS A.5: the higher version wins,
// and on a tie with different content Central wins.
func decide(role string, local localTrip, incoming TripPayload, incomingDeleted int) outcome {
	switch {
	case incoming.Version > local.Version:
		return applyNewer
	case incoming.Version < local.Version:
		return skipOlder
	case sameContent(local, incoming, incomingDeleted):
		return skipIdentical
	case role == config.RoleCentral:
		return keepLocalAndLogConflict
	default:
		return applyCentralWinner
	}
}

// ServeHTTP applies one replicated change idempotently without writing outbox rows.
func (receiver *Receiver) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		writeReplicateError(writer, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	entry, incoming, err := decodeEntry(request.Body)
	if err != nil {
		writeReplicateError(writer, http.StatusBadRequest, err.Error())
		return
	}
	if receiver.DB == nil {
		writeReplicateError(writer, http.StatusServiceUnavailable, "receiver has no database")
		return
	}
	if err := receiver.apply(request.Context(), entry, incoming); err != nil {
		receiver.logEvent(eventlog.KindError, "replicate %s trip %d failed: %v", entry.Op, entry.TripID, err)
		writeReplicateError(writer, http.StatusInternalServerError, err.Error())
		return
	}
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(http.StatusOK)
	_, _ = writer.Write([]byte(`{"status":"ok"}`))
}

func decodeEntry(body io.Reader) (Entry, TripPayload, error) {
	raw, err := io.ReadAll(io.LimitReader(body, maxReplicateBodyBytes))
	if err != nil {
		return Entry{}, TripPayload{}, fmt.Errorf("read replicate body: %w", err)
	}
	var entry Entry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return Entry{}, TripPayload{}, fmt.Errorf("decode entry: %w", err)
	}
	if err := validateEntry(entry); err != nil {
		return Entry{}, TripPayload{}, err
	}
	var incoming TripPayload
	if err := json.Unmarshal(entry.Payload, &incoming); err != nil {
		return Entry{}, TripPayload{}, fmt.Errorf("decode payload: %w", err)
	}
	if incoming.TripID != 0 && incoming.TripID != entry.TripID {
		return Entry{}, TripPayload{}, fmt.Errorf(
			"payload trip_id %d does not match entry trip_id %d", incoming.TripID, entry.TripID)
	}
	return entry, normalizePayload(incoming, entry.TripID), nil
}

func validateEntry(entry Entry) error {
	switch {
	case entry.TripID <= 0:
		return fmt.Errorf("invalid trip_id %d", entry.TripID)
	case !validOperation(entry.Op):
		return fmt.Errorf("invalid op %q", entry.Op)
	case len(entry.Payload) == 0:
		return errors.New("missing entry payload")
	}
	return nil
}

func normalizePayload(payload TripPayload, tripID int64) TripPayload {
	if payload.TripID == 0 {
		payload.TripID = tripID
	}
	if payload.UpdatedAt.IsZero() {
		payload.UpdatedAt = time.Now()
	}
	payload.UpdatedAt = payload.UpdatedAt.UTC().Truncate(time.Microsecond)
	return payload
}

func deletedFlag(operation string) int {
	if operation == "DELETE" {
		return 1
	}
	return 0
}

func (receiver *Receiver) apply(ctx context.Context, entry Entry, incoming TripPayload) error {
	incomingDeleted := deletedFlag(entry.Op)

	return db.WithTx(ctx, receiver.DB, sql.LevelReadCommitted, func(tx *sql.Tx) error {
		if err := setReceiverLockWait(ctx, tx); err != nil {
			return err
		}
		local, found, err := loadLocalForUpdate(ctx, tx, entry.TripID)
		if err != nil {
			return err
		}
		if !found {
			return receiver.insertMissing(ctx, tx, entry, incoming, incomingDeleted)
		}
		return receiver.resolve(ctx, tx, entry, local, incoming, incomingDeleted)
	})
}

func setReceiverLockWait(ctx context.Context, tx *sql.Tx) error {
	query := fmt.Sprintf("SET SESSION innodb_lock_wait_timeout = %d", receiverLockWaitSeconds)
	_, err := tx.ExecContext(ctx, query)
	return err
}

func (receiver *Receiver) insertMissing(
	ctx context.Context, tx *sql.Tx, entry Entry, incoming TripPayload, incomingDeleted int,
) error {
	if err := insertIncoming(ctx, tx, incoming, incomingDeleted); err != nil {
		return err
	}
	receiver.logEvent(eventlog.KindRepl, "applied %s trip %d v%d (inserted)",
		entry.Op, entry.TripID, incoming.Version)
	return nil
}

func (receiver *Receiver) resolve(
	ctx context.Context, tx *sql.Tx, entry Entry, local localTrip, incoming TripPayload,
	incomingDeleted int,
) error {
	switch decide(receiver.Role, local, incoming, incomingDeleted) {
	case applyNewer:
		if err := updateIncoming(ctx, tx, incoming, incomingDeleted); err != nil {
			return err
		}
		receiver.logEvent(eventlog.KindRepl, "applied %s trip %d v%d (was v%d)",
			entry.Op, entry.TripID, incoming.Version, local.Version)
	case skipOlder:
		receiver.logEvent(eventlog.KindRepl, "skipped %s trip %d v%d (local v%d is newer)",
			entry.Op, entry.TripID, incoming.Version, local.Version)
	case keepLocalAndLogConflict:
		source := resolveSource(receiver.Role, entry, incoming.PickupMonth)
		if err := recordConflict(ctx, tx, source, local, incoming); err != nil {
			return err
		}
		receiver.logEvent(eventlog.KindRepl, "conflict trip %d v%d from %s: central wins",
			entry.TripID, incoming.Version, source)
	case applyCentralWinner:
		if err := updateIncoming(ctx, tx, incoming, incomingDeleted); err != nil {
			return err
		}
		receiver.logEvent(eventlog.KindRepl, "conflict trip %d v%d: applied central winner",
			entry.TripID, incoming.Version)
	}
	return nil
}

func loadLocalForUpdate(ctx context.Context, tx *sql.Tx, tripID int64) (localTrip, bool, error) {
	var local localTrip
	err := tx.QueryRowContext(ctx, selectLocalForUpdate, tripID).Scan(
		&local.TripID, &local.TaxiType, &local.PickupDatetime, &local.PULocationID,
		&local.FareAmount, &local.PickupMonth, &local.Version, &local.UpdatedAt, &local.Deleted,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return localTrip{}, false, nil
	}
	return local, err == nil, err
}

// columnValues lists the replicated columns in the order of insertReplicatedTrip,
// without trip_id.
func (payload TripPayload) columnValues(deleted int) []any {
	return []any{
		payload.TaxiType, payload.PickupDatetime.UTC(), payload.PULocationID,
		payload.FareAmount, payload.PickupMonth, payload.Version, payload.UpdatedAt, deleted,
	}
}

func insertIncoming(ctx context.Context, tx *sql.Tx, payload TripPayload, deleted int) error {
	arguments := append([]any{payload.TripID}, payload.columnValues(deleted)...)
	_, err := tx.ExecContext(ctx, insertReplicatedTrip, arguments...)
	return err
}

func updateIncoming(ctx context.Context, tx *sql.Tx, payload TripPayload, deleted int) error {
	arguments := append(payload.columnValues(deleted), payload.TripID)
	_, err := tx.ExecContext(ctx, updateReplicatedTrip, arguments...)
	return err
}

func sameContent(local localTrip, incoming TripPayload, incomingDeleted int) bool {
	return local.TaxiType == incoming.TaxiType &&
		formatPickup(local.PickupDatetime) == formatPickup(incoming.PickupDatetime) &&
		local.PULocationID == incoming.PULocationID &&
		sameFare(local.FareAmount, incoming.FareAmount) &&
		local.PickupMonth == incoming.PickupMonth &&
		local.Deleted == incomingDeleted
}

func formatPickup(pickup time.Time) string {
	return pickup.UTC().Format(sample.TimeLayout)
}

func sameFare(left, right float64) bool {
	return math.Round(left*100) == math.Round(right*100)
}

func resolveSource(role string, entry Entry, pickupMonth int) string {
	if entry.SourceNode != "" {
		return entry.SourceNode
	}
	if role != config.RoleCentral {
		return config.RoleCentral
	}
	owner, err := fragment.Owner(fragment.Row{PickupMonth: pickupMonth})
	if err != nil {
		return config.RoleCentral
	}
	return owner
}

func recordConflict(
	ctx context.Context, tx *sql.Tx, source string, local localTrip, incoming TripPayload,
) error {
	localJSON, err := json.Marshal(local)
	if err != nil {
		return err
	}
	incomingJSON, err := json.Marshal(incoming)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, insertConflictLog,
		incoming.TripID, incoming.Version, source, config.RoleCentral,
		string(localJSON), string(incomingJSON),
	)
	return err
}

func (receiver *Receiver) logEvent(kind, format string, args ...any) {
	logEvent(receiver.Events, kind, format, args...)
}

func writeReplicateError(writer http.ResponseWriter, status int, message string) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(map[string]string{"error": message})
}
