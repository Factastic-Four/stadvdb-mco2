package replication

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
)

const receiverBaseTripID int64 = 9_100_000_000

var (
	pickupTime  = time.Date(2025, 3, 4, 8, 30, 0, 0, time.UTC)
	updatedTime = time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)
)

func tripPayload(tripID int64, version int, fare float64) TripPayload {
	return TripPayload{
		TripID: tripID, TaxiType: 1, PickupDatetime: pickupTime, PULocationID: 161,
		FareAmount: fare, PickupMonth: 3, Version: version, UpdatedAt: updatedTime,
	}
}

func localTripOf(payload TripPayload, deleted int) localTrip {
	return localTrip{TripPayload: payload, Deleted: deleted}
}

func entryBody(t *testing.T, operation string, payload TripPayload) *bytes.Reader {
	t.Helper()
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(Entry{
		TripID: payload.TripID, Op: operation, Payload: rawPayload, SourceNode: config.RoleFrag2,
	})
	if err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(raw)
}

func TestGivenIncomingAndLocalTrips_WhenDeciding_ThenTheConflictRuleDecides(t *testing.T) {
	local := localTripOf(tripPayload(1, 2, 10), 0)
	cases := []struct {
		name     string
		role     string
		incoming TripPayload
		deleted  int
		want     outcome
	}{
		{"higher version applies", config.RoleFrag2, tripPayload(1, 3, 99), 0, applyNewer},
		{"lower version is skipped", config.RoleCentral, tripPayload(1, 1, 99), 0, skipOlder},
		{"same version and content is skipped", config.RoleCentral, tripPayload(1, 2, 10), 0, skipIdentical},
		{"same version, other fare, on central keeps local", config.RoleCentral, tripPayload(1, 2, 11), 0, keepLocalAndLogConflict},
		{"same version, other fare, on fragment applies central's copy", config.RoleFrag2, tripPayload(1, 2, 11), 0, applyCentralWinner},
		{"same version, only the deleted flag differs, on central keeps local", config.RoleCentral, tripPayload(1, 2, 10), 1, keepLocalAndLogConflict},
		{"fare equal to the cent is the same content", config.RoleCentral, tripPayload(1, 2, 10.004), 0, skipIdentical},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := decide(testCase.role, local, testCase.incoming, testCase.deleted)
			if got != testCase.want {
				t.Errorf("got outcome %d, want %d", got, testCase.want)
			}
		})
	}
}

func TestGivenSourceNodeOrRole_WhenResolvingConflictSource_ThenTheMostSpecificWins(t *testing.T) {
	cases := []struct {
		name  string
		role  string
		entry Entry
		month int
		want  string
	}{
		{"entry names its source", config.RoleCentral, Entry{SourceNode: config.RoleFrag3}, 3, config.RoleFrag3},
		{"central without source uses the month's owner", config.RoleCentral, Entry{}, 3, config.RoleFrag2},
		{"central without source and a bad month falls back to central", config.RoleCentral, Entry{}, 99, config.RoleCentral},
		{"fragment without source assumes central", config.RoleFrag2, Entry{}, 3, config.RoleCentral},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := resolveSource(testCase.role, testCase.entry, testCase.month); got != testCase.want {
				t.Errorf("got %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestGivenRequestBodies_WhenDecoding_ThenOnlyCompleteEntriesPass(t *testing.T) {
	valid := entryBody(t, "UPDATE", tripPayload(5, 2, 10))
	validBytes := new(bytes.Buffer)
	validBytes.ReadFrom(valid)
	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{"complete entry", validBytes.String(), ""},
		{"not json", "nope", "decode entry"},
		{"zero trip id", `{"trip_id":0,"op":"UPDATE","payload":"e30="}`, "invalid trip_id"},
		{"unknown op", `{"trip_id":5,"op":"TRUNCATE","payload":"e30="}`, "invalid op"},
		{"missing payload", `{"trip_id":5,"op":"UPDATE"}`, "missing entry payload"},
		{"payload not json", `{"trip_id":5,"op":"UPDATE","payload":"bm9wZQ=="}`, "decode payload"},
		{"payload names another trip", `{"trip_id":5,"op":"UPDATE","payload":"eyJUcmlwSUQiOjZ9"}`, "does not match"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, _, err := decodeEntry(strings.NewReader(testCase.body))
			switch {
			case testCase.wantErr == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case testCase.wantErr != "" && (err == nil || !strings.Contains(err.Error(), testCase.wantErr)):
				t.Errorf("got %v, want an error containing %q", err, testCase.wantErr)
			}
		})
	}
}

func TestGivenPayloadWithoutTripIDOrTimestamp_WhenDecoding_ThenBothAreFilled(t *testing.T) {
	body := `{"trip_id":5,"op":"UPDATE","payload":"e30="}`
	_, incoming, err := decodeEntry(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if incoming.TripID != 5 || incoming.UpdatedAt.IsZero() {
		t.Errorf("got %+v, want trip id 5 and a timestamp", incoming)
	}
}

func TestGivenBadRequests_WhenServing_ThenTheStatusIsAClientError(t *testing.T) {
	receiver := &Receiver{Role: config.RoleCentral}
	cases := []struct {
		name   string
		method string
		body   string
		want   int
	}{
		{"get is not allowed", http.MethodGet, "", http.StatusMethodNotAllowed},
		{"empty body", http.MethodPost, "", http.StatusBadRequest},
		{"unknown op", http.MethodPost, `{"trip_id":5,"op":"X","payload":"e30="}`, http.StatusBadRequest},
		{"valid entry but no database", http.MethodPost, `{"trip_id":5,"op":"UPDATE","payload":"e30="}`, http.StatusServiceUnavailable},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			receiver.ServeHTTP(recorder, httptest.NewRequest(testCase.method, "/internal/replicate", strings.NewReader(testCase.body)))
			if recorder.Code != testCase.want {
				t.Errorf("got %d, want %d", recorder.Code, testCase.want)
			}
		})
	}
}

type storedTrip struct {
	found   bool
	fare    float64
	version int
	deleted int
}

func seedLocalTrip(t *testing.T, database *sql.DB, payload TripPayload, deleted int) {
	t.Helper()
	_, err := database.Exec(insertReplicatedTrip, append([]any{payload.TripID}, payload.columnValues(deleted)...)...)
	if err != nil {
		t.Fatalf("seed trip %d: %v", payload.TripID, err)
	}
	t.Cleanup(func() {
		database.Exec(`DELETE FROM trips WHERE trip_id = ?`, payload.TripID)
		database.Exec(`DELETE FROM conflict_log WHERE trip_id = ?`, payload.TripID)
	})
}

func storedTripOf(t *testing.T, database *sql.DB, tripID int64) storedTrip {
	t.Helper()
	var stored storedTrip
	err := database.QueryRow(`SELECT fare_amount, version, deleted FROM trips WHERE trip_id = ?`, tripID).
		Scan(&stored.fare, &stored.version, &stored.deleted)
	if err == sql.ErrNoRows {
		return storedTrip{}
	}
	if err != nil {
		t.Fatal(err)
	}
	stored.found = true
	return stored
}

func countRows(t *testing.T, database *sql.DB, table string, tripID int64) int {
	t.Helper()
	var count int
	query := `SELECT COUNT(*) FROM ` + table + ` WHERE trip_id = ?`
	if err := database.QueryRow(query, tripID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func replicate(t *testing.T, receiver *Receiver, operation string, payload TripPayload) int {
	t.Helper()
	recorder := httptest.NewRecorder()
	receiver.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/internal/replicate", entryBody(t, operation, payload)))
	return recorder.Code
}

func TestGivenMissingTrip_WhenInsertReplicated_ThenRowIsInsertedAndAnswered200(t *testing.T) {
	database := openOutboxDB(t, "repl_receiver_test")
	tripID := receiverBaseTripID + 1
	t.Cleanup(func() { database.Exec(`DELETE FROM trips WHERE trip_id = ?`, tripID) })
	receiver := &Receiver{DB: database, Role: config.RoleFrag2}

	status := replicate(t, receiver, "INSERT", tripPayload(tripID, 1, 12.5))

	if stored := storedTripOf(t, database, tripID); status != http.StatusOK || !stored.found || stored.fare != 12.5 || stored.version != 1 || stored.deleted != 0 {
		t.Errorf("status %d, stored %+v, want 200 and the inserted row", status, stored)
	}
}

func TestGivenHigherVersion_WhenUpdateReplicated_ThenLocalRowIsUpdated(t *testing.T) {
	database := openOutboxDB(t, "repl_receiver_test")
	tripID := receiverBaseTripID + 2
	seedLocalTrip(t, database, tripPayload(tripID, 1, 10), 0)

	status := replicate(t, &Receiver{DB: database, Role: config.RoleFrag2}, "UPDATE", tripPayload(tripID, 2, 20))

	if stored := storedTripOf(t, database, tripID); status != http.StatusOK || stored.fare != 20 || stored.version != 2 {
		t.Errorf("status %d, stored %+v, want fare 20 at version 2", status, stored)
	}
}

func TestGivenLowerVersion_WhenReplicated_ThenLocalRowIsKeptAndAnswered200(t *testing.T) {
	database := openOutboxDB(t, "repl_receiver_test")
	tripID := receiverBaseTripID + 3
	seedLocalTrip(t, database, tripPayload(tripID, 3, 30), 0)

	status := replicate(t, &Receiver{DB: database, Role: config.RoleFrag2}, "UPDATE", tripPayload(tripID, 2, 20))

	if stored := storedTripOf(t, database, tripID); status != http.StatusOK || stored.fare != 30 || stored.version != 3 {
		t.Errorf("status %d, stored %+v, want the local fare 30 at version 3", status, stored)
	}
}

func TestGivenTieWithOtherContent_WhenReplicatedToCentral_ThenLocalWinsAndOneConflictIsLoggedEvenWhenResent(t *testing.T) {
	database := openOutboxDB(t, "repl_receiver_test")
	tripID := receiverBaseTripID + 4
	seedLocalTrip(t, database, tripPayload(tripID, 2, 30), 0)
	receiver := &Receiver{DB: database, Role: config.RoleCentral}

	firstStatus := replicate(t, receiver, "UPDATE", tripPayload(tripID, 2, 20))
	secondStatus := replicate(t, receiver, "UPDATE", tripPayload(tripID, 2, 20))

	stored := storedTripOf(t, database, tripID)
	conflicts := countRows(t, database, "conflict_log", tripID)
	if firstStatus != http.StatusOK || secondStatus != http.StatusOK || stored.fare != 30 || conflicts != 1 {
		t.Errorf("statuses %d and %d, stored %+v, conflict rows %d, want 200s, fare 30 and 1 conflict row",
			firstStatus, secondStatus, stored, conflicts)
	}
}

func TestGivenTieWithOtherContent_WhenReplicatedToFragment_ThenCentralsCopyIsApplied(t *testing.T) {
	database := openOutboxDB(t, "repl_receiver_test")
	tripID := receiverBaseTripID + 5
	seedLocalTrip(t, database, tripPayload(tripID, 2, 30), 0)

	status := replicate(t, &Receiver{DB: database, Role: config.RoleFrag2}, "UPDATE", tripPayload(tripID, 2, 20))

	stored := storedTripOf(t, database, tripID)
	if status != http.StatusOK || stored.fare != 20 || countRows(t, database, "conflict_log", tripID) != 0 {
		t.Errorf("status %d, stored %+v, want fare 20 and no conflict row on a fragment", status, stored)
	}
}

func TestGivenDeleteOperation_WhenReplicated_ThenRowIsSoftDeletedAtTheNewVersion(t *testing.T) {
	database := openOutboxDB(t, "repl_receiver_test")
	tripID := receiverBaseTripID + 6
	seedLocalTrip(t, database, tripPayload(tripID, 1, 10), 0)

	status := replicate(t, &Receiver{DB: database, Role: config.RoleFrag2}, "DELETE", tripPayload(tripID, 2, 10))

	if stored := storedTripOf(t, database, tripID); status != http.StatusOK || !stored.found || stored.deleted != 1 || stored.version != 2 {
		t.Errorf("status %d, stored %+v, want the row kept with deleted=1 at version 2", status, stored)
	}
}

func TestGivenAnyChange_WhenReplicated_ThenTheReceiverWritesNoOutboxRow(t *testing.T) {
	database := openOutboxDB(t, "repl_receiver_test")
	tripID := receiverBaseTripID + 7
	seedLocalTrip(t, database, tripPayload(tripID, 1, 10), 0)
	receiver := &Receiver{DB: database, Role: config.RoleFrag2}

	replicate(t, receiver, "UPDATE", tripPayload(tripID, 2, 20))
	replicate(t, receiver, "DELETE", tripPayload(tripID, 3, 20))

	if outboxRows := countRows(t, database, "replication_log", tripID); outboxRows != 0 {
		t.Errorf("got %d outbox rows, want 0 so replication cannot loop", outboxRows)
	}
}

func TestGivenSameChangeTwice_WhenReplicated_ThenTheSecondDeliveryChangesNothing(t *testing.T) {
	database := openOutboxDB(t, "repl_receiver_test")
	tripID := receiverBaseTripID + 8
	seedLocalTrip(t, database, tripPayload(tripID, 1, 10), 0)
	receiver := &Receiver{DB: database, Role: config.RoleCentral}

	replicate(t, receiver, "UPDATE", tripPayload(tripID, 2, 20))
	secondStatus := replicate(t, receiver, "UPDATE", tripPayload(tripID, 2, 20))

	stored := storedTripOf(t, database, tripID)
	if secondStatus != http.StatusOK || stored.version != 2 || stored.fare != 20 || countRows(t, database, "conflict_log", tripID) != 0 {
		t.Errorf("status %d, stored %+v, want 200, version 2 and no conflict row", secondStatus, stored)
	}
}

func TestGivenMissingTrip_WhenDeleteReplicated_ThenRowIsInsertedSoftDeleted(t *testing.T) {
	database := openOutboxDB(t, "repl_receiver_test")
	tripID := receiverBaseTripID + 9
	t.Cleanup(func() {
		database.Exec(`DELETE FROM trips WHERE trip_id = ?`, tripID)
		database.Exec(`DELETE FROM replication_log WHERE trip_id = ?`, tripID)
	})
	receiver := &Receiver{DB: database, Role: config.RoleFrag2}

	status := replicate(t, receiver, "DELETE", tripPayload(tripID, 2, 15))

	stored := storedTripOf(t, database, tripID)
	if status != http.StatusOK || !stored.found || stored.deleted != 1 || stored.version != 2 {
		t.Errorf("status %d, stored %+v, want 200 and soft-deleted row at version 2", status, stored)
	}
	if outboxRows := countRows(t, database, "replication_log", tripID); outboxRows != 0 {
		t.Errorf("got %d outbox rows, want 0", outboxRows)
	}
}

func TestGivenTieWithDifferentDeletedFlag_WhenReplicatedToFragment_ThenCentralsDeleteApplies(t *testing.T) {
	database := openOutboxDB(t, "repl_receiver_test")
	tripID := receiverBaseTripID + 10
	seedLocalTrip(t, database, tripPayload(tripID, 2, 10), 0)

	status := replicate(t, &Receiver{DB: database, Role: config.RoleFrag2}, "DELETE", tripPayload(tripID, 2, 10))

	stored := storedTripOf(t, database, tripID)
	if status != http.StatusOK || !stored.found || stored.deleted != 1 || stored.version != 2 ||
		countRows(t, database, "conflict_log", tripID) != 0 {
		t.Errorf("status %d, stored %+v, want soft delete applied with no conflict row", status, stored)
	}
}

func TestGivenTieOnFrag3_WhenReplicatedFromCentral_ThenCentralsCopyApplies(t *testing.T) {
	database := openOutboxDB(t, "repl_receiver_test")
	tripID := receiverBaseTripID + 11
	local := tripPayload(tripID, 2, 30)
	local.PickupMonth = 9
	seedLocalTrip(t, database, local, 0)

	incoming := local
	incoming.FareAmount = 42.5
	status := replicate(t, &Receiver{DB: database, Role: config.RoleFrag3}, "UPDATE", incoming)

	stored := storedTripOf(t, database, tripID)
	if status != http.StatusOK || stored.fare != 42.5 || countRows(t, database, "conflict_log", tripID) != 0 {
		t.Errorf("status %d, stored %+v, want fare 42.5 and no conflict row on frag3", status, stored)
	}
}

func TestGivenTieWithoutSourceNode_WhenReplicatedToCentral_ThenOwnerIsLoggedAsSource(t *testing.T) {
	database := openOutboxDB(t, "repl_receiver_test")
	tripID := receiverBaseTripID + 12
	seedLocalTrip(t, database, tripPayload(tripID, 2, 30), 0)

	rawPayload, err := json.Marshal(tripPayload(tripID, 2, 20))
	if err != nil {
		t.Fatal(err)
	}
	rawEntry, err := json.Marshal(Entry{TripID: tripID, Op: "UPDATE", Payload: rawPayload})
	if err != nil {
		t.Fatal(err)
	}

	recorder := httptest.NewRecorder()
	receiver := &Receiver{DB: database, Role: config.RoleCentral}
	receiver.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/internal/replicate", bytes.NewReader(rawEntry)))

	var sourceNode, winnerNode string
	err = database.QueryRow(`SELECT source_node, winner_node FROM conflict_log WHERE trip_id = ?`, tripID).
		Scan(&sourceNode, &winnerNode)
	if recorder.Code != http.StatusOK || err != nil || sourceNode != config.RoleFrag2 || winnerNode != config.RoleCentral {
		t.Errorf("status %d, source=%q, winner=%q, err=%v", recorder.Code, sourceNode, winnerNode, err)
	}
}
