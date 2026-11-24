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
	maxReplicateBodyBytes = 1 << 20
	receiverLockWaitSecs  = 5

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

// ServeHTTP applies one replicated change idempotently without writing outbox rows.
func (r *Receiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		writeReplicateError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	entry, incoming, err := decodeEntry(req)
	if err != nil {
		writeReplicateError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := r.apply(req.Context(), entry, incoming); err != nil {
		r.logf(eventlog.KindError, "replicate %s trip %d failed: %v", entry.Op, entry.TripID, err)
		writeReplicateError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

func decodeEntry(req *http.Request) (Entry, TripPayload, error) {
	body, err := io.ReadAll(io.LimitReader(req.Body, maxReplicateBodyBytes))
	if err != nil {
		return Entry{}, TripPayload{}, fmt.Errorf("read replicate body: %w", err)
	}
	var entry Entry
	if err := json.Unmarshal(body, &entry); err != nil {
		return Entry{}, TripPayload{}, fmt.Errorf("decode entry: %w", err)
	}
	if entry.TripID <= 0 {
		return Entry{}, TripPayload{}, fmt.Errorf("invalid trip_id %d", entry.TripID)
	}
	switch entry.Op {
	case "INSERT", "UPDATE", "DELETE":
	default:
		return Entry{}, TripPayload{}, fmt.Errorf("invalid op %q", entry.Op)
	}
	if len(entry.Payload) == 0 {
		return Entry{}, TripPayload{}, errors.New("missing entry payload")
	}
	var incoming TripPayload
	if err := json.Unmarshal(entry.Payload, &incoming); err != nil {
		return Entry{}, TripPayload{}, fmt.Errorf("decode payload: %w", err)
	}
	if incoming.TripID == 0 {
		incoming.TripID = entry.TripID
	}
	if incoming.UpdatedAt.IsZero() {
		incoming.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
	} else {
		incoming.UpdatedAt = incoming.UpdatedAt.UTC().Truncate(time.Microsecond)
	}
	return entry, incoming, nil
}

func (r *Receiver) apply(ctx context.Context, entry Entry, incoming TripPayload) error {
	incomingDeleted := 0
	if entry.Op == "DELETE" {
		incomingDeleted = 1
	}

	return db.WithTx(ctx, r.DB, sql.LevelReadCommitted, func(tx *sql.Tx) error {
		lockSQL := fmt.Sprintf("SET SESSION innodb_lock_wait_timeout = %d", receiverLockWaitSecs)
		if _, err := tx.ExecContext(ctx, lockSQL); err != nil {
			return err
		}

		local, found, err := loadLocalForUpdate(ctx, tx, entry.TripID)
		if err != nil {
			return err
		}
		if !found {
			if err := insertIncoming(ctx, tx, incoming, incomingDeleted); err != nil {
				return err
			}
			r.logf(eventlog.KindRepl, "applied %s trip %d v%d (inserted)",
				entry.Op, entry.TripID, incoming.Version)
			return nil
		}

		switch {
		case incoming.Version > local.Version:
			if err := updateIncoming(ctx, tx, incoming, incomingDeleted); err != nil {
				return err
			}
			r.logf(eventlog.KindRepl, "applied %s trip %d v%d (was v%d)",
				entry.Op, entry.TripID, incoming.Version, local.Version)
		case incoming.Version < local.Version:
			r.logf(eventlog.KindRepl, "skipped %s trip %d v%d (local v%d is newer)",
				entry.Op, entry.TripID, incoming.Version, local.Version)
		case sameContent(local, incoming, incomingDeleted):
			// Identical version and content: idempotent skip.
		case r.Role == config.RoleCentral:
			source := resolveSource(r.Role, entry, incoming.PickupMonth)
			if err := recordConflict(ctx, tx, entry.TripID, incoming.Version, source, local, incoming); err != nil {
				return err
			}
			r.logf(eventlog.KindRepl, "conflict trip %d v%d from %s: central wins",
				entry.TripID, incoming.Version, source)
		default:
			if err := updateIncoming(ctx, tx, incoming, incomingDeleted); err != nil {
				return err
			}
			r.logf(eventlog.KindRepl, "conflict trip %d v%d: applied central winner",
				entry.TripID, incoming.Version)
		}
		return nil
	})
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
	if err != nil {
		return localTrip{}, false, err
	}
	return local, true, nil
}

func insertIncoming(ctx context.Context, tx *sql.Tx, p TripPayload, deleted int) error {
	_, err := tx.ExecContext(ctx, insertReplicatedTrip,
		p.TripID, p.TaxiType, p.PickupDatetime.UTC(), p.PULocationID,
		p.FareAmount, p.PickupMonth, p.Version, p.UpdatedAt, deleted,
	)
	return err
}

func updateIncoming(ctx context.Context, tx *sql.Tx, p TripPayload, deleted int) error {
	_, err := tx.ExecContext(ctx, updateReplicatedTrip,
		p.TaxiType, p.PickupDatetime.UTC(), p.PULocationID,
		p.FareAmount, p.PickupMonth, p.Version, p.UpdatedAt, deleted, p.TripID,
	)
	return err
}

func sameContent(local localTrip, incoming TripPayload, incomingDeleted int) bool {
	return local.TaxiType == incoming.TaxiType &&
		local.PickupDatetime.UTC().Format(sample.TimeLayout) == incoming.PickupDatetime.UTC().Format(sample.TimeLayout) &&
		local.PULocationID == incoming.PULocationID &&
		math.Round(local.FareAmount*100) == math.Round(incoming.FareAmount*100) &&
		local.PickupMonth == incoming.PickupMonth &&
		local.Deleted == incomingDeleted
}

func resolveSource(role string, entry Entry, pickupMonth int) string {
	if entry.SourceNode != "" {
		return entry.SourceNode
	}
	if role == config.RoleCentral {
		if owner, err := fragment.Owner(fragment.Row{PickupMonth: pickupMonth}); err == nil {
			return owner
		}
	}
	return config.RoleCentral
}

func recordConflict(
	ctx context.Context, tx *sql.Tx, tripID int64, version int, source string,
	local localTrip, incoming TripPayload,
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
		tripID, version, source, config.RoleCentral, string(localJSON), string(incomingJSON),
	)
	return err
}

func (r *Receiver) logf(kind, format string, args ...any) {
	if r.Events != nil {
		r.Events.Addf(kind, format, args...)
		return
	}
	eventlog.Default().Addf(kind, format, args...)
}

func writeReplicateError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
