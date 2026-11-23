package api

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/testdb"
	"stadvdb-mco2/internal/web"
)

const (
	dbTestSchema = "mco2_api_test"
	dbTripID     = 7_100_000_001
	missingTrip  = dbTripID + 998
)

func realAPI(t *testing.T, lockWait time.Duration) http.Handler {
	t.Helper()
	d := testdb.Open(t, dbTestSchema)
	testdb.SeedTrip(t, d, dbTripID)
	tmpl, err := web.Templates()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Role: config.RoleCentral, NodeID: "test", DefaultIsolation: "READ COMMITTED", LockWait: lockWait}
	return New(cfg, d, tmpl, nil).Handler()
}

func tripURL(id int64, action string) string {
	return fmt.Sprintf("/api/trips/%d/%s", id, action)
}

func tripOf(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	trip, _ := decode(t, rec)["trip"].(map[string]any)
	return trip
}

func TestRealReadAndUpdateGive200And404(t *testing.T) {
	h := realAPI(t, time.Second)
	rec := send(h, "POST", tripURL(dbTripID, "read"), "")
	trip := tripOf(t, rec)
	if rec.Code != http.StatusOK || trip["version"] != 1.0 || trip["fare_amount"] != 10.0 {
		t.Fatalf("read: %d %s", rec.Code, rec.Body.String())
	}
	rec = send(h, "POST", tripURL(dbTripID, "update?isolation=RR&lock=true"),
		`{"fare_amount":12.5}`)
	trip = tripOf(t, rec)
	if rec.Code != http.StatusOK || trip["version"] != 2.0 || trip["fare_amount"] != 12.5 {
		t.Fatalf("update: %d %s", rec.Code, rec.Body.String())
	}
	for _, path := range []string{tripURL(missingTrip, "read"), tripURL(missingTrip, "update")} {
		if rec = send(h, "POST", path, `{"fare_amount":1}`); rec.Code != http.StatusNotFound {
			t.Errorf("%s: got %d, want 404", path, rec.Code)
		}
	}
}

func TestRealBadInputGives400(t *testing.T) {
	h := realAPI(t, time.Second)
	for _, path := range []string{
		tripURL(dbTripID, "read?isolation=bogus"),
		tripURL(dbTripID, "read?hold_ms=10001"),
		tripURL(dbTripID, "read?lock=maybe"),
	} {
		if rec := send(h, "POST", path, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400", path, rec.Code)
		}
	}
}

func TestRealLockTimeoutGives409WithTheMySQLText(t *testing.T) {
	h := realAPI(t, time.Second)
	var wg sync.WaitGroup
	var first, second int
	var secondBody string
	wg.Add(2)
	go func() {
		defer wg.Done()
		first = send(h, "POST", tripURL(dbTripID, "update?lock=true&hold_ms=3000"),
			`{"fare_amount":20}`).Code
	}()
	go func() {
		defer wg.Done()
		time.Sleep(300 * time.Millisecond)
		rec := send(h, "POST", tripURL(dbTripID, "update?lock=true"), `{"fare_amount":30}`)
		second, secondBody = rec.Code, rec.Body.String()
	}()
	wg.Wait()
	if first != http.StatusOK || second != http.StatusConflict ||
		!strings.Contains(secondBody, "1205") {
		t.Errorf("got %d and %d %s, want 200 and 409 with error 1205", first, second, secondBody)
	}
}

func TestRealInsertUpdateDeleteGiveSuccessAndQueueOneOutboxRowEach(t *testing.T) {
	d := testdb.Open(t, dbTestSchema)
	tmpl, err := web.Templates()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Role: config.RoleCentral, NodeID: "test", DefaultIsolation: "READ COMMITTED"}
	h := New(cfg, d, tmpl, nil).Handler()

	rec := send(h, "POST", "/api/trips", validInsert)
	trip := tripOf(t, rec)
	if rec.Code != http.StatusCreated || trip["version"] != 1.0 {
		t.Fatalf("insert: %d %s", rec.Code, rec.Body.String())
	}
	id := int64(trip["trip_id"].(float64))
	t.Cleanup(func() {
		d.Exec(`DELETE FROM trips WHERE trip_id = ?`, id)
		d.Exec(`DELETE FROM replication_log WHERE trip_id = ?`, id)
	})

	if rec = send(h, "POST", tripURL(id, "update"), `{"fare_amount":12.5}`); rec.Code != http.StatusOK {
		t.Fatalf("update: %d %s", rec.Code, rec.Body.String())
	}
	if rec = send(h, "POST", tripURL(id, "delete"), ""); rec.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}

	for _, path := range []string{tripURL(id, "read"), tripURL(id, "delete"),
		tripURL(id, "update")} {
		if rec = send(h, "POST", path, `{"fare_amount":1}`); rec.Code != http.StatusNotFound {
			t.Errorf("%s after delete: got %d, want 404", path, rec.Code)
		}
	}

	ops := outboxOps(t, d, id)
	if want := "INSERT UPDATE DELETE"; strings.Join(ops, " ") != want {
		t.Errorf("outbox ops %v, want %s", ops, want)
	}
}

func outboxOps(t *testing.T, d *sql.DB, id int64) []string {
	t.Helper()
	rows, err := d.Query(
		`SELECT op FROM replication_log WHERE trip_id = ? AND status = 'PENDING' ORDER BY log_id`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ops []string
	for rows.Next() {
		var op string
		if err := rows.Scan(&op); err != nil {
			t.Fatal(err)
		}
		ops = append(ops, op)
	}
	return ops
}
