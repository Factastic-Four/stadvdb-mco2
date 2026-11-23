package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	MaxListLimit     = 100
	maxListOffset    = 10_000_000
	maxSearchDigits  = 18
	listQueryTimeout = 5 * time.Second
	tripColumnsQuery = `SELECT trip_id, taxi_type, pickup_datetime, pu_location_id,
		fare_amount, pickup_month, version, updated_at FROM trips`
	listAllQuery = tripColumnsQuery + ` WHERE deleted = 0 ORDER BY trip_id LIMIT ? OFFSET ?`
	listOneQuery = tripColumnsQuery + ` WHERE trip_id = ? AND deleted = 0 ORDER BY trip_id LIMIT ? OFFSET ?`
)

var ErrBadListArgs = errors.New("bad list arguments")

type TripRow struct {
	TripID         int64
	TaxiType       int
	PickupDatetime time.Time
	PULocationID   int
	FareAmount     float64
	PickupMonth    int
	Version        int
	UpdatedAt      time.Time
}

func parseSearch(search string) (int64, bool, error) {
	search = strings.TrimSpace(search)
	if search == "" {
		return 0, false, nil
	}
	id, err := strconv.ParseInt(search, 10, 64)
	if err != nil || id < 1 || len(search) > maxSearchDigits {
		return 0, false, fmt.Errorf("%w: search must be a trip id (digits only)", ErrBadListArgs)
	}
	return id, true, nil
}

func checkListArgs(limit, offset int) error {
	if limit < 1 || limit > MaxListLimit {
		return fmt.Errorf("%w: limit must be from 1 to %d", ErrBadListArgs, MaxListLimit)
	}
	if offset < 0 || offset > maxListOffset {
		return fmt.Errorf("%w: offset must be from 0 to %d", ErrBadListArgs, maxListOffset)
	}
	return nil
}

func ListTrips(
	ctx context.Context, d *sql.DB, limit, offset int, search string,
) ([]TripRow, error) {
	empty := []TripRow{}
	if d == nil {
		return empty, errors.New("no database")
	}
	if err := checkListArgs(limit, offset); err != nil {
		return empty, err
	}
	id, filtered, err := parseSearch(search)
	if err != nil {
		return empty, err
	}
	ctx, cancel := context.WithTimeout(ctx, listQueryTimeout)
	defer cancel()
	rows, err := queryTrips(ctx, d, id, filtered, limit, offset)
	if err != nil {
		return empty, fmt.Errorf("list trips: %w", err)
	}
	return rows, nil
}

func queryTrips(
	ctx context.Context, d *sql.DB, id int64, filtered bool, limit, offset int,
) ([]TripRow, error) {
	query, args := listAllQuery, []any{limit, offset}
	if filtered {
		query, args = listOneQuery, []any{id, limit, offset}
	}
	result, err := d.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer result.Close()
	return scanTrips(result)
}

func scanTrips(result *sql.Rows) ([]TripRow, error) {
	trips := []TripRow{}
	for result.Next() {
		var row TripRow
		err := result.Scan(&row.TripID, &row.TaxiType, &row.PickupDatetime, &row.PULocationID,
			&row.FareAmount, &row.PickupMonth, &row.Version, &row.UpdatedAt)
		if err != nil {
			return nil, err
		}
		trips = append(trips, row)
	}
	return trips, result.Err()
}

const getTripQuery = tripColumnsQuery + ` WHERE trip_id = ? AND deleted = 0`

func GetTrip(ctx context.Context, d *sql.DB, tripID int64) (TripRow, error) {
	var row TripRow
	if d == nil {
		return row, errors.New("no database")
	}
	if tripID < 1 {
		return row, fmt.Errorf("%w: trip id must be positive", ErrBadListArgs)
	}
	ctx, cancel := context.WithTimeout(ctx, listQueryTimeout)
	defer cancel()
	err := d.QueryRowContext(ctx, getTripQuery, tripID).Scan(&row.TripID, &row.TaxiType,
		&row.PickupDatetime, &row.PULocationID, &row.FareAmount, &row.PickupMonth,
		&row.Version, &row.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return row, fmt.Errorf("trip %d: %w", tripID, ErrNotFound)
	}
	return row, err
}
