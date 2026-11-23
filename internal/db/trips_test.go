package db

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"
)

func fakeTripRow(id int64) []driver.Value {
	moment := time.Date(2025, 7, 4, 8, 30, 0, 0, time.UTC)
	return []driver.Value{id, int64(1), moment, int64(161), 12.5, int64(7), int64(3), moment}
}

func TestListTripsReturnsRowsInOrder(t *testing.T) {
	d, rec := openFake(t)
	rec.queryRows = [][]driver.Value{fakeTripRow(1), fakeTripRow(2)}
	rows, err := ListTrips(context.Background(), d, 25, 50, "")
	if err != nil || len(rows) != 2 || rows[0].TripID != 1 || rows[1].Version != 3 {
		t.Fatalf("got %+v, %v", rows, err)
	}
	if rows[0].FareAmount != 12.5 || rows[0].PickupMonth != 7 || rows[0].PULocationID != 161 {
		t.Errorf("columns were not scanned correctly: %+v", rows[0])
	}
	if !strings.Contains(rec.queries[0], "WHERE deleted = 0") ||
		!strings.Contains(rec.queries[0], "LIMIT") {
		t.Errorf("unexpected query %q", rec.queries[0])
	}
	if rec.queryArgs[0][0].Value != int64(25) || rec.queryArgs[0][1].Value != int64(50) {
		t.Errorf("limit and offset were not passed: %v", rec.queryArgs[0])
	}
}

func TestListTripsSearchFiltersByTripID(t *testing.T) {
	d, rec := openFake(t)
	rec.queryRows = [][]driver.Value{fakeTripRow(77)}
	rows, err := ListTrips(context.Background(), d, 25, 0, " 77 ")
	if err != nil || len(rows) != 1 {
		t.Fatalf("got %+v, %v", rows, err)
	}
	if !strings.Contains(rec.queries[0], "WHERE trip_id = ?") ||
		rec.queryArgs[0][0].Value != int64(77) {
		t.Errorf("query %q args %v", rec.queries[0], rec.queryArgs[0])
	}
}

func TestListTripsEmptyResultIsAnEmptyNonNilList(t *testing.T) {
	d, _ := openFake(t)
	rows, err := ListTrips(context.Background(), d, 25, 0, "")
	if err != nil || rows == nil || len(rows) != 0 {
		t.Errorf("got %#v, %v", rows, err)
	}
}

func TestListTripsBadArgumentsGiveAnEmptyListAndNoQuery(t *testing.T) {
	d, rec := openFake(t)
	cases := []struct {
		name          string
		limit, offset int
		search        string
	}{
		{"zero limit", 0, 0, ""},
		{"huge limit", MaxListLimit + 1, 0, ""},
		{"negative offset", 25, -1, ""},
		{"huge offset", 25, maxListOffset + 1, ""},
		{"letters", 25, 0, "abc"},
		{"negative id", 25, 0, "-5"},
		{"zero id", 25, 0, "0"},
		{"sql", 25, 0, "1 OR 1=1"},
		{"too many digits", 25, 0, "1234567890123456789"},
	}
	for _, c := range cases {
		rows, err := ListTrips(context.Background(), d, c.limit, c.offset, c.search)
		if rows == nil || len(rows) != 0 || !errors.Is(err, ErrBadListArgs) {
			t.Errorf("%s: got %#v, %v", c.name, rows, err)
		}
	}
	if len(rec.queries) != 0 {
		t.Errorf("bad arguments must not reach the database: %v", rec.queries)
	}
}

func TestListTripsFailedQueryGivesAnEmptyListAndTheError(t *testing.T) {
	d, rec := openFake(t)
	rec.queryErr = errors.New("connection lost")
	rows, err := ListTrips(context.Background(), d, 25, 0, "")
	if rows == nil || len(rows) != 0 || !errors.Is(err, rec.queryErr) {
		t.Errorf("got %#v, %v", rows, err)
	}
	if errors.Is(err, ErrBadListArgs) {
		t.Error("a database failure is not a bad-arguments error")
	}
}

func TestListTripsBadRowGivesAnEmptyList(t *testing.T) {
	d, rec := openFake(t)
	broken := fakeTripRow(1)
	broken[3] = "not a number"
	rec.queryRows = [][]driver.Value{fakeTripRow(2), broken}
	rows, err := ListTrips(context.Background(), d, 25, 0, "")
	if err == nil || rows == nil || len(rows) != 0 {
		t.Errorf("got %#v, %v", rows, err)
	}
}

func TestListTripsWithoutADatabase(t *testing.T) {
	rows, err := ListTrips(context.Background(), nil, 25, 0, "")
	if err == nil || rows == nil || len(rows) != 0 {
		t.Errorf("got %#v, %v", rows, err)
	}
}

func TestGetTripReturnsTheRow(t *testing.T) {
	d, rec := openFake(t)
	rec.queryRows = [][]driver.Value{fakeTripRow(9)}
	row, err := GetTrip(context.Background(), d, 9)
	if err != nil || row.TripID != 9 || row.Version != 3 || row.PickupMonth != 7 {
		t.Fatalf("got %+v, %v", row, err)
	}
	if !strings.Contains(rec.queries[0], "WHERE trip_id = ?") ||
		rec.queryArgs[0][0].Value != int64(9) {
		t.Errorf("query %q args %v", rec.queries[0], rec.queryArgs[0])
	}
}

func TestGetTripMissingRowIsNotFound(t *testing.T) {
	d, _ := openFake(t)
	_, err := GetTrip(context.Background(), d, 4)
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v, want ErrNotFound", err)
	}
}

func TestGetTripBadInputAndFailures(t *testing.T) {
	d, rec := openFake(t)
	if _, err := GetTrip(context.Background(), d, 0); !errors.Is(err, ErrBadListArgs) {
		t.Errorf("id 0: %v", err)
	}
	if len(rec.queries) != 0 {
		t.Error("a bad id must not reach the database")
	}
	rec.queryErr = errors.New("connection lost")
	if _, err := GetTrip(context.Background(), d, 3); !errors.Is(err, rec.queryErr) ||
		errors.Is(err, ErrNotFound) {
		t.Errorf("a database failure should pass through: %v", err)
	}
	if _, err := GetTrip(context.Background(), nil, 3); err == nil {
		t.Error("no database should fail")
	}
}
