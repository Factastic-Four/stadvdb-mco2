package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/txn"
	"stadvdb-mco2/internal/web"

	"github.com/go-sql-driver/mysql"
)

type fakeStore struct {
	trip      txn.Trip
	version   int
	err       error
	calls     int
	gotOpts   txn.Options
	gotID     int64
	gotFields txn.UpdateFields
	gotTrip   txn.Trip
}

func (f *fakeStore) ReadTwice(_ context.Context, opts txn.Options, id int64) ([]txn.Trip, error) {
	return []txn.Trip{{TripID: id, FareAmount: 10, Version: 1}, {TripID: id, FareAmount: 20, Version: 2}}, nil
}

func (f *fakeStore) Read(_ context.Context, opts txn.Options, id int64) (txn.Trip, error) {
	f.calls++
	f.gotOpts, f.gotID = opts, id
	return f.trip, f.err
}

func (f *fakeStore) Update(
	_ context.Context, opts txn.Options, id int64, fields txn.UpdateFields,
) (txn.Trip, error) {
	f.calls++
	f.gotOpts, f.gotID, f.gotFields = opts, id, fields
	return f.trip, f.err
}

func (f *fakeStore) Insert(_ context.Context, opts txn.Options, trip txn.Trip) (txn.Trip, error) {
	f.calls++
	f.gotOpts, f.gotTrip = opts, trip
	return f.trip, f.err
}

func (f *fakeStore) Delete(_ context.Context, opts txn.Options, id int64) (int, error) {
	f.calls++
	f.gotOpts, f.gotID = opts, id
	return f.version, f.err
}

func sampleTrip() txn.Trip {
	return txn.Trip{
		TripID:         42,
		TaxiType:       1,
		PickupDatetime: time.Date(2025, 7, 4, 8, 30, 0, 0, time.UTC),
		PULocationID:   161,
		FareAmount:     12.5,
		PickupMonth:    7,
		Version:        3,
		UpdatedAt:      time.Date(2025, 7, 4, 9, 0, 0, 0, time.UTC),
	}
}

func newTripAPI(t *testing.T, store Store, defaultIsolation string) http.Handler {
	t.Helper()
	tmpl, err := web.Templates()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Role: "frag2", NodeID: "frag2", DefaultIsolation: defaultIsolation}
	return New(cfg, nil, tmpl, nil).WithStore(store).Handler()
}

func send(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("response is not JSON: %q", rec.Body.String())
	}
	return out
}

const validInsert = `{"taxi_type":2,"pickup_datetime":"2025-03-01 10:20:30",` +
	`"pu_location_id":7,"fare_amount":9.5}`

func TestMapError(t *testing.T) {
	deadlock := &mysql.MySQLError{Number: 1213}
	timeout := &mysql.MySQLError{Number: 1205}
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"not found", db.ErrNotFound, http.StatusNotFound},
		{"wrapped not found", fmt.Errorf("trip 4: %w", db.ErrNotFound), http.StatusNotFound},
		{"deadlock", deadlock, http.StatusConflict},
		{"txn deadlock", fmt.Errorf("%w: %w", txn.ErrDeadlock, deadlock), http.StatusConflict},
		{"txn timeout", fmt.Errorf("%w: %w", txn.ErrLockTimeout, timeout), http.StatusConflict},
		{"txn invalid", fmt.Errorf("%w: hold", txn.ErrInvalid), http.StatusBadRequest},
		{"lock timeout", fmt.Errorf("update: %w", timeout), http.StatusConflict},
		{"node down", db.ErrNodeDown, http.StatusServiceUnavailable},
		{"not implemented", db.ErrNotImplemented, http.StatusNotImplemented},
		{"other", errors.New("boom"), http.StatusInternalServerError},
		{"other mysql", &mysql.MySQLError{Number: 1062}, http.StatusInternalServerError},
	}
	for _, c := range cases {
		status, message := mapError(c.err)
		if status != c.want || message == "" {
			t.Errorf("%s: got %d %q, want %d", c.name, status, message, c.want)
		}
	}
}

func TestParseHold(t *testing.T) {
	good := map[string]time.Duration{"": 0, "0": 0, "250": 250 * time.Millisecond}
	good["10000"] = 10 * time.Second
	for text, want := range good {
		if got, err := parseHold(text); err != nil || got != want {
			t.Errorf("parseHold(%q) = %v, %v; want %v", text, got, err, want)
		}
	}
	for _, text := range []string{"-1", "10001", "abc", "1.5", " 5"} {
		if _, err := parseHold(text); err == nil {
			t.Errorf("parseHold(%q) should fail", text)
		}
	}
}

func TestParseOptions(t *testing.T) {
	opts, err := parseOptions(url.Values{"isolation": {"rr"}, "hold_ms": {"50"}}, "")
	if err != nil || opts.Level != sql.LevelRepeatableRead || opts.Hold != 50*time.Millisecond {
		t.Errorf("got %+v, %v", opts, err)
	}
	opts, err = parseOptions(url.Values{}, "SER")
	if err != nil || opts.Level != sql.LevelSerializable {
		t.Errorf("env default not used: %+v, %v", opts, err)
	}
	opts, err = parseOptions(url.Values{"isolation": {"RU"}}, "SER")
	if err != nil || opts.Level != sql.LevelReadUncommitted {
		t.Errorf("query should beat the env default: %+v, %v", opts, err)
	}
	opts, err = parseOptions(url.Values{"lock": {"true"}}, "RC")
	if err != nil || !opts.Lock {
		t.Errorf("lock=true not read: %+v, %v", opts, err)
	}
	opts, err = parseOptions(url.Values{}, "RC")
	if err != nil || !opts.Lock {
		t.Errorf("lock should default to true: %+v, %v", opts, err)
	}
	opts, err = parseOptions(url.Values{"lock": {"false"}}, "RC")
	if err != nil || opts.Lock {
		t.Errorf("lock=false should turn the lock off: %+v, %v", opts, err)
	}
	if _, err = parseOptions(url.Values{"lock": {"maybe"}}, "RC"); err == nil {
		t.Error("a bad lock value should fail")
	}
	if _, err = parseOptions(url.Values{}, ""); err == nil {
		t.Error("no isolation and no default should fail")
	}
}

func TestParseTripID(t *testing.T) {
	if id, err := parseTripID("17"); err != nil || id != 17 {
		t.Errorf("got %d, %v", id, err)
	}
	for _, text := range []string{"0", "-3", "abc", "1.5", "", "99999999999999999999"} {
		if _, err := parseTripID(text); err == nil {
			t.Errorf("parseTripID(%q) should fail", text)
		}
	}
}

func TestBadQueryParametersGive400AndSkipTheStore(t *testing.T) {
	store := &fakeStore{}
	h := newTripAPI(t, store, "")
	paths := []string{
		"/api/trips/1/read",
		"/api/trips/1/read?isolation=snapshot",
		"/api/trips/1/read?isolation=RC&hold_ms=-5",
		"/api/trips/1/read?isolation=RC&hold_ms=10001",
		"/api/trips/1/read?isolation=RC&hold_ms=abc",
		"/api/trips/abc/read?isolation=RC",
		"/api/trips/0/read?isolation=RC",
		"/api/trips/-4/delete?isolation=RC",
		"/api/trips/0/update?isolation=RC",
	}
	for _, path := range paths {
		rec := send(h, "POST", path, `{"fare_amount":1}`)
		if rec.Code != http.StatusBadRequest || decode(t, rec)["error"] == nil {
			t.Errorf("%s: got %d %s, want 400 with an error", path, rec.Code, rec.Body.String())
		}
	}
	if rec := send(h, "POST", "/api/trips?isolation=nope", validInsert); rec.Code != 400 {
		t.Errorf("insert with bad isolation: %d", rec.Code)
	}
	if store.calls != 0 {
		t.Errorf("the store was called %d times for bad requests", store.calls)
	}
}

func TestBadBodiesGive400(t *testing.T) {
	store := &fakeStore{}
	h := newTripAPI(t, store, "RC")
	bodies := map[string]string{
		"empty":            ``,
		"not json":         `{nope`,
		"two values":       validInsert + validInsert,
		"unknown field":    `{"taxi_type":1,"colour":"red"}`,
		"missing field":    `{"taxi_type":1,"fare_amount":3}`,
		"bad taxi type":    strings.Replace(validInsert, `"taxi_type":2`, `"taxi_type":3`, 1),
		"negative fare":    strings.Replace(validInsert, `9.5`, `-1`, 1),
		"bad datetime":     strings.Replace(validInsert, `2025-03-01 10:20:30`, `2025-03-01`, 1),
		"iso datetime":     strings.Replace(validInsert, `01 10`, `01T10`, 1),
		"wrong type":       strings.Replace(validInsert, `9.5`, `"cheap"`, 1),
		"bad location":     strings.Replace(validInsert, `"pu_location_id":7`, `"pu_location_id":0`, 1),
		"bad trip id":      strings.Replace(validInsert, `{`, `{"trip_id":-1,`, 1),
		"pickup_month set": strings.Replace(validInsert, `{`, `{"pickup_month":3,`, 1),
	}
	for name, body := range bodies {
		rec := send(h, "POST", "/api/trips", body)
		if rec.Code != http.StatusBadRequest || decode(t, rec)["error"] == nil {
			t.Errorf("insert %s: got %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if store.calls != 0 {
		t.Errorf("the store was called %d times for bad bodies", store.calls)
	}
}

func TestBadUpdateBodiesGive400(t *testing.T) {
	store := &fakeStore{}
	h := newTripAPI(t, store, "RC")
	bodies := map[string]string{
		"empty":                ``,
		"nothing to update":    `{}`,
		"unknown field":        `{"colour":"red"}`,
		"change trip id":       `{"trip_id":9,"fare_amount":1}`,
		"change pickup":        `{"pickup_datetime":"2025-01-01 00:00:00"}`,
		"change pickup month":  `{"pickup_month":12,"fare_amount":1}`,
		"negative fare":        `{"fare_amount":-0.01}`,
		"bad taxi type":        `{"taxi_type":0}`,
		"bad location":         `{"pu_location_id":99999}`,
		"wrong type":           `{"fare_amount":"1"}`,
		"array instead of obj": `[1]`,
	}
	for name, body := range bodies {
		rec := send(h, "POST", "/api/trips/5/update", body)
		if rec.Code != http.StatusBadRequest || decode(t, rec)["error"] == nil {
			t.Errorf("update %s: got %d %s", name, rec.Code, rec.Body.String())
		}
	}
	rec := send(h, "POST", "/api/trips/5/update", `{"pickup_month":12}`)
	if !strings.Contains(rec.Body.String(), "pickup_month cannot be changed") {
		t.Errorf("the message should name the protected field: %s", rec.Body.String())
	}
	if store.calls != 0 {
		t.Errorf("the store was called %d times for bad bodies", store.calls)
	}
}

func TestBodyTooLargeGives413(t *testing.T) {
	h := newTripAPI(t, &fakeStore{}, "RC")
	big := `{"taxi_type":1,"pad":"` + strings.Repeat("x", maxBodyBytes) + `"}`
	for _, path := range []string{"/api/trips", "/api/trips/1/update"} {
		if rec := send(h, "POST", path, big); rec.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s: got %d, want 413", path, rec.Code)
		}
	}
}

func TestReadSuccess(t *testing.T) {
	store := &fakeStore{trip: sampleTrip()}
	h := newTripAPI(t, store, "")
	rec := send(h, "POST", "/api/trips/42/read?isolation=rr&hold_ms=120", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	body := decode(t, rec)
	trip := body["trip"].(map[string]any)
	want := map[string]any{
		"trip_id": 42.0, "taxi_type": 1.0, "pickup_datetime": "2025-07-04 08:30:00",
		"pu_location_id": 161.0, "fare_amount": 12.5, "pickup_month": 7.0, "version": 3.0,
	}
	for key, value := range want {
		if trip[key] != value {
			t.Errorf("trip.%s = %v, want %v", key, trip[key], value)
		}
	}
	if body["version"] != 3.0 || body["node"] != "frag2" || body["isolation"] != "REPEATABLE READ" {
		t.Errorf("unexpected envelope %v", body)
	}
	if _, found := body["duration_ms"]; !found {
		t.Error("duration_ms is missing")
	}
	if store.gotID != 42 || store.gotOpts.Level != sql.LevelRepeatableRead ||
		store.gotOpts.Hold != 120*time.Millisecond {
		t.Errorf("the store got %d %+v", store.gotID, store.gotOpts)
	}
}

func TestUpdateSuccessPassesOnlyTheGivenFields(t *testing.T) {
	store := &fakeStore{trip: sampleTrip()}
	h := newTripAPI(t, store, "SER")
	rec := send(h, "POST", "/api/trips/42/update", `{"fare_amount":20.25,"taxi_type":2}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	fields := store.gotFields
	if fields.FareAmount == nil || *fields.FareAmount != 20.25 || *fields.TaxiType != 2 ||
		fields.PULocationID != nil {
		t.Errorf("unexpected fields %+v", fields)
	}
	if decode(t, rec)["isolation"] != "SERIALIZABLE" {
		t.Error("the env default isolation should have been used")
	}
}

func TestUpdateWithBothFareFieldsGives400(t *testing.T) {
	store := &fakeStore{trip: sampleTrip()}
	h := newTripAPI(t, store, "RC")
	rec := send(h, "POST", "/api/trips/42/update", `{"fare_amount":1,"fare_delta":2}`)
	if rec.Code != http.StatusBadRequest ||
		decode(t, rec)["error"] != "send fare_amount or fare_delta, not both" || store.calls != 0 {
		t.Errorf("got %d %s, store calls %d", rec.Code, rec.Body.String(), store.calls)
	}
}

func TestUpdatePassesAFareDeltaOn(t *testing.T) {
	store := &fakeStore{trip: sampleTrip()}
	rec := send(newTripAPI(t, store, "RC"), "POST", "/api/trips/42/update", `{"fare_delta":-2.5}`)
	fields := store.gotFields
	if rec.Code != http.StatusOK || fields.FareDelta == nil || *fields.FareDelta != -2.5 ||
		fields.FareAmount != nil {
		t.Errorf("got %d, fields %+v", rec.Code, fields)
	}
}

func TestInsertSuccessReturns201AndDerivesTheMonth(t *testing.T) {
	store := &fakeStore{trip: sampleTrip()}
	h := newTripAPI(t, store, "RC")
	rec := send(h, "POST", "/api/trips", validInsert)
	if rec.Code != http.StatusCreated {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
	got := store.gotTrip
	if got.TaxiType != 2 || got.PULocationID != 7 || got.FareAmount != 9.5 ||
		got.PickupMonth != 3 || got.TripID != 0 {
		t.Errorf("the store got %+v", got)
	}
	if decode(t, rec)["trip"] == nil {
		t.Error("the response should include the trip")
	}
}

func TestInsertRejectsAClientTripID(t *testing.T) {
	store := &fakeStore{trip: sampleTrip()}
	h := newTripAPI(t, store, "RC")
	for _, value := range []string{"900", "-1", "0", "null", `"900"`} {
		body := strings.Replace(validInsert, `{`, `{"trip_id":`+value+`,`, 1)
		rec := send(h, "POST", "/api/trips", body)
		if rec.Code != http.StatusBadRequest ||
			decode(t, rec)["error"] != "trip_id is chosen by the node" {
			t.Errorf("trip_id %s: got %d %s", value, rec.Code, rec.Body.String())
		}
	}
	if store.calls != 0 {
		t.Errorf("the store was called %d times", store.calls)
	}
}

func TestDeleteSuccessHasVersionAndNoTrip(t *testing.T) {
	store := &fakeStore{version: 6}
	h := newTripAPI(t, store, "RC")
	rec := send(h, "POST", "/api/trips/9/delete", "")
	body := decode(t, rec)
	if rec.Code != http.StatusOK || body["version"] != 6.0 || body["trip"] != nil {
		t.Errorf("got %d %v", rec.Code, body)
	}
	if store.gotID != 9 {
		t.Errorf("the store got id %d", store.gotID)
	}
}

func TestStoreErrorsMapToStatusCodesOnEveryRoute(t *testing.T) {
	cases := map[int]error{
		http.StatusNotFound:            db.ErrNotFound,
		http.StatusConflict:            &mysql.MySQLError{Number: 1213},
		http.StatusBadRequest:          txn.ErrInvalid,
		http.StatusServiceUnavailable:  db.ErrNodeDown,
		http.StatusNotImplemented:      db.ErrNotImplemented,
		http.StatusInternalServerError: errors.New("boom"),
	}
	routes := map[string]string{
		"/api/trips/1/read":   ``,
		"/api/trips/1/update": `{"fare_amount":1}`,
		"/api/trips/1/delete": ``,
		"/api/trips":          validInsert,
	}
	for want, storeErr := range cases {
		h := newTripAPI(t, &fakeStore{err: storeErr}, "RC")
		for path, body := range routes {
			rec := send(h, "POST", path, body)
			if rec.Code != want || decode(t, rec)["error"] == nil {
				t.Errorf("%s with %v: got %d %s, want %d", path, storeErr, rec.Code,
					rec.Body.String(), want)
			}
		}
	}
}

func TestRequestsAreLoggedAsTxnEvents(t *testing.T) {
	events, err := eventlog.NewLog("frag2", 10)
	if err != nil {
		t.Fatal(err)
	}
	eventlog.SetDefault(events)
	t.Cleanup(func() { eventlog.SetDefault(nil) })
	h := newTripAPI(t, &fakeStore{err: db.ErrNotFound}, "RC")
	send(h, "POST", "/api/trips/42/read?hold_ms=5", "")
	recent := events.Recent(10)
	if len(recent) != 2 || recent[0].Kind != eventlog.KindTxn || recent[1].Kind != eventlog.KindTxn {
		t.Fatalf("expected two TXN events, got %+v", recent)
	}
	start, end := recent[1].Message, recent[0].Message
	for _, part := range []string{"read trip 42", "start", "READ COMMITTED", "hold=5ms"} {
		if !strings.Contains(start, part) {
			t.Errorf("start event %q is missing %q", start, part)
		}
	}
	for _, part := range []string{"read trip 42", "end", "result=404", "duration="} {
		if !strings.Contains(end, part) {
			t.Errorf("end event %q is missing %q", end, part)
		}
	}
}

func TestTripToJSON(t *testing.T) {
	got := tripToJSON(sampleTrip())
	if got.PickupDatetime != "2025-07-04 08:30:00" || got.TripID != 42 || got.Version != 3 {
		t.Errorf("unexpected %+v", got)
	}
	if !strings.HasPrefix(got.UpdatedAt, "2025-07-04 09:00:00") {
		t.Errorf("updated_at %q", got.UpdatedAt)
	}
}

func TestSimulatedCrashStillAnswers503OnTripRoutes(t *testing.T) {
	store := &fakeStore{trip: sampleTrip()}
	h := newTripAPI(t, store, "RC")
	send(h, "POST", "/admin/down", "")
	for _, path := range []string{"/api/trips/1/read", "/api/trips/1/delete", "/api/trips"} {
		if rec := send(h, "POST", path, validInsert); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s while down: %d, want 503", path, rec.Code)
		}
	}
	if store.calls != 0 {
		t.Error("the store must not be reached while the node is down")
	}
}

func TestLockAndLockWaitReachTheStore(t *testing.T) {
	store := &fakeStore{trip: sampleTrip()}
	tmpl, err := web.Templates()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DefaultIsolation: "RC", LockWait: 2 * time.Second}
	h := New(cfg, nil, tmpl, nil).WithStore(store).Handler()
	rec := send(h, "POST", "/api/trips/42/update?lock=true", `{"fare_amount":1}`)
	if rec.Code != http.StatusOK || !store.gotOpts.Lock || store.gotOpts.LockWait != 2*time.Second {
		t.Errorf("got %d, options %+v", rec.Code, store.gotOpts)
	}
}

func TestWritesLockByDefaultUnlessTurnedOff(t *testing.T) {
	routes := map[string]string{
		"/api/trips/42/update": `{"fare_amount":1}`,
		"/api/trips/42/delete": ``,
	}
	for path, body := range routes {
		for query, want := range map[string]bool{"": true, "?lock=false": false} {
			store := &fakeStore{trip: sampleTrip()}
			rec := send(newTripAPI(t, store, "RC"), "POST", path+query, body)
			if rec.Code != http.StatusOK || store.gotOpts.Lock != want {
				t.Errorf("%s%s: got %d, lock %t, want %t", path, query, rec.Code,
					store.gotOpts.Lock, want)
			}
		}
	}
}

func TestBadLockGives400(t *testing.T) {
	h := newTripAPI(t, &fakeStore{}, "RC")
	for _, path := range []string{"/api/trips/1/read?lock=maybe", "/api/trips/1/update?lock=2"} {
		if rec := send(h, "POST", path, `{"fare_amount":1}`); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400", path, rec.Code)
		}
	}
}
