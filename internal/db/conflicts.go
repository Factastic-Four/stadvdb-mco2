package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const listConflictsQuery = `SELECT trip_id, version, source_node, winner_node,
	local_payload, incoming_payload, created_at
	FROM conflict_log ORDER BY created_at DESC, id DESC LIMIT ?`

type ConflictRow struct {
	TripID          int64
	Version         int
	SourceNode      string
	WinnerNode      string
	LocalPayload    []byte
	IncomingPayload []byte
	CreatedAt       time.Time
}

func ListConflicts(ctx context.Context, d *sql.DB, limit int) ([]ConflictRow, error) {
	if d == nil {
		return nil, errors.New("no database")
	}
	if limit < 1 || limit > MaxListLimit {
		return nil, fmt.Errorf("%w: limit must be from 1 to %d", ErrBadListArgs, MaxListLimit)
	}
	ctx, cancel := context.WithTimeout(ctx, listQueryTimeout)
	defer cancel()
	result, err := d.QueryContext(ctx, listConflictsQuery, limit)
	if err != nil {
		return nil, fmt.Errorf("list conflicts: %w", err)
	}
	defer result.Close()
	return scanConflicts(result)
}

func scanConflicts(result *sql.Rows) ([]ConflictRow, error) {
	var conflicts []ConflictRow
	for result.Next() {
		var row ConflictRow
		err := result.Scan(&row.TripID, &row.Version, &row.SourceNode, &row.WinnerNode,
			&row.LocalPayload, &row.IncomingPayload, &row.CreatedAt)
		if err != nil {
			return nil, fmt.Errorf("scan conflict: %w", err)
		}
		conflicts = append(conflicts, row)
	}
	return conflicts, result.Err()
}
