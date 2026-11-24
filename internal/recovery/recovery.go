// Package recovery brings a node back in sync after it was down and verifies
// that row counts and versions match across the cluster.
package recovery

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/peer"
	"stadvdb-mco2/internal/replication"
	"stadvdb-mco2/internal/status"
)

const (
	recoveryWaitTimeout  = 15 * time.Second
	recoveryPollInterval = 250 * time.Millisecond
	stateQueryTimeout    = 5 * time.Second
	maxChangedRows       = 5000

	summaryQuery = `
		SELECT
			CAST(COALESCE(SUM(CASE WHEN deleted = 0 THEN 1 ELSE 0 END), 0) AS SIGNED),
			COUNT(*),
			CAST(COALESCE(SUM(version), 0) AS SIGNED),
			COALESCE(BIT_XOR(CRC32(CONCAT_WS(':',
				trip_id, taxi_type, DATE_FORMAT(pickup_datetime, '%Y-%m-%d %H:%i:%s'),
				pu_location_id, fare_amount, pickup_month, version, deleted
			))), 0)
		FROM trips
		WHERE pickup_month BETWEEN ? AND ?
	`
	changedRowsQuery = `
		SELECT trip_id, version, deleted, fare_amount, pickup_month
		FROM trips
		WHERE version > 1 OR deleted = 1 OR trip_id >= 1000000000
		ORDER BY trip_id
		LIMIT ?
	`
)

// HalfSummary holds aggregate counts, version sum, and content/version checksum for a month range.
type HalfSummary struct {
	ActiveCount int64  `json:"active_count"`
	TotalCount  int64  `json:"total_count"`
	VersionSum  int64  `json:"version_sum"`
	Checksum    uint64 `json:"checksum"`
}

// TripVersion captures the version and key state of a mutated, deleted, or newly inserted trip.
type TripVersion struct {
	TripID      int64   `json:"trip_id"`
	Version     int     `json:"version"`
	Deleted     int     `json:"deleted"`
	FareAmount  float64 `json:"fare_amount"`
	PickupMonth int     `json:"pickup_month"`
}

// NodeState is returned by GET /internal/state for cluster-wide verification.
type NodeState struct {
	Role        string        `json:"role"`
	Frag2       HalfSummary   `json:"frag2"`
	Frag3       HalfSummary   `json:"frag3"`
	ChangedRows []TripVersion `json:"changed_rows,omitempty"`
}

// VerifyReport summarizes row count and version convergence across all three nodes.
type VerifyReport struct {
	Converged     bool             `json:"converged"`
	RowCounts     map[string]int64 `json:"row_counts"`
	PendingOutbox map[string]int64 `json:"pending_outbox"`
	VersionSums   map[string]int64 `json:"version_sums"`
	Mismatches    []string         `json:"mismatches,omitempty"`
	Unavailable   []string         `json:"unavailable,omitempty"`
}

// InspectState queries the local node's fragment summaries and changed trip versions.
func InspectState(ctx context.Context, d *sql.DB, role string) (NodeState, error) {
	ctx, cancel := context.WithTimeout(ctx, stateQueryTimeout)
	defer cancel()

	frag2Sum, err := queryHalfSummary(ctx, d, 1, 6)
	if err != nil {
		return NodeState{}, fmt.Errorf("frag2 summary: %w", err)
	}
	frag3Sum, err := queryHalfSummary(ctx, d, 7, 12)
	if err != nil {
		return NodeState{}, fmt.Errorf("frag3 summary: %w", err)
	}
	changed, err := queryChangedRows(ctx, d)
	if err != nil {
		return NodeState{}, fmt.Errorf("changed rows: %w", err)
	}
	return NodeState{
		Role:        role,
		Frag2:       frag2Sum,
		Frag3:       frag3Sum,
		ChangedRows: changed,
	}, nil
}

func queryHalfSummary(ctx context.Context, d *sql.DB, minMonth, maxMonth int) (HalfSummary, error) {
	var s HalfSummary
	err := d.QueryRowContext(ctx, summaryQuery, minMonth, maxMonth).Scan(
		&s.ActiveCount, &s.TotalCount, &s.VersionSum, &s.Checksum,
	)
	return s, err
}

func queryChangedRows(ctx context.Context, d *sql.DB) ([]TripVersion, error) {
	rows, err := d.QueryContext(ctx, changedRowsQuery, maxChangedRows)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TripVersion
	for rows.Next() {
		var tv TripVersion
		if err := rows.Scan(&tv.TripID, &tv.Version, &tv.Deleted, &tv.FareAmount, &tv.PickupMonth); err != nil {
			return nil, err
		}
		out = append(out, tv)
	}
	return out, rows.Err()
}

// Recover wakes peers to replay missed changes to this node, flushes this node's
// own outbox, waits for reachable outboxes to empty, and verifies convergence.
func Recover(
	ctx context.Context, cfg config.Config, d *sql.DB, peers *peer.Client, events *eventlog.Log,
) (VerifyReport, error) {
	if peers == nil {
		peers = peer.NewClient(cfg)
	}
	logEvent(events, eventlog.KindRecovery, "recovery started for %s", cfg.Role)

	// Step 1: ask peers holding rows for us to flush immediately.
	for _, peerRole := range peersFor(cfg.Role) {
		path := "/internal/flush?target=" + cfg.Role
		if err := peers.Do(ctx, peerRole, http.MethodPost, path, nil, nil); err != nil {
			logEvent(events, eventlog.KindRecovery, "peer %s unreachable during recovery: %v", peerRole, err)
		} else {
			logEvent(events, eventlog.KindRecovery, "asked %s to flush missed changes", peerRole)
		}
	}

	// Step 2: flush this node's own PENDING outbox.
	replication.FlushAll()

	// Step 3: wait until reachable outboxes are empty twice in a row (ALGORITHMS B.3).
	report := waitAndVerify(ctx, cfg.Role, peers)
	if report.Converged {
		logEvent(events, eventlog.KindRecovery,
			"recovery complete and verified: central=%d frag2=%d frag3=%d",
			report.RowCounts[config.RoleCentral],
			report.RowCounts[config.RoleFrag2],
			report.RowCounts[config.RoleFrag3],
		)
	} else {
		logEvent(events, eventlog.KindRecovery,
			"recovery finished (mismatches=%d, unavailable=%d): %v %v",
			len(report.Mismatches), len(report.Unavailable), report.Mismatches, report.Unavailable)
	}
	return report, nil
}

func peersFor(role string) []string {
	if role == config.RoleCentral {
		return []string{config.RoleFrag2, config.RoleFrag3}
	}
	return []string{config.RoleCentral}
}

func waitAndVerify(ctx context.Context, selfRole string, peers *peer.Client) VerifyReport {
	deadline := time.Now().Add(recoveryWaitTimeout)
	zeroStreak := 0

	for {
		report := Verify(ctx, peers)
		if report.Converged {
			zeroStreak++
			if zeroStreak >= 2 {
				return report
			}
		} else {
			zeroStreak = 0
			// If central itself is down while a fragment recovers, don't block 15s on central.
			if selfRole != config.RoleCentral && contains(report.Unavailable, config.RoleCentral) {
				return report
			}
		}

		if time.Now().After(deadline) {
			return report
		}
		select {
		case <-ctx.Done():
			return report
		case <-time.After(recoveryPollInterval):
		}
	}
}

// Verify checks pending outbox counts, row counts, version sums, checksums, and
// changed trip versions across central, frag2, and frag3.
func Verify(ctx context.Context, peers *peer.Client) VerifyReport {
	roles := []string{config.RoleCentral, config.RoleFrag2, config.RoleFrag3}
	report := VerifyReport{
		RowCounts:     map[string]int64{},
		PendingOutbox: map[string]int64{},
		VersionSums:   map[string]int64{},
	}

	statuses := make(map[string]status.Status, len(roles))
	states := make(map[string]NodeState, len(roles))
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, role := range roles {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st, err := peers.Status(ctx, role)
			mu.Lock()
			if err != nil {
				report.Unavailable = append(report.Unavailable, fmt.Sprintf("%s: %v", role, err))
				mu.Unlock()
				return
			}
			if !st.Up {
				report.Unavailable = append(report.Unavailable, fmt.Sprintf("%s: down", role))
				mu.Unlock()
				return
			}
			if !st.DBOK {
				report.Unavailable = append(report.Unavailable, fmt.Sprintf("%s: db error: %s", role, st.Error))
				mu.Unlock()
				return
			}
			statuses[role] = st
			report.RowCounts[role] = st.RowCount
			report.PendingOutbox[role] = st.PendingOutbox
			if st.PendingOutbox > 0 {
				report.Mismatches = append(report.Mismatches,
					fmt.Sprintf("%s has %d pending outbox entries", role, st.PendingOutbox))
			}
			mu.Unlock()

			var ns NodeState
			if err := peers.Do(ctx, role, http.MethodGet, "/internal/state", nil, &ns); err != nil {
				mu.Lock()
				report.Unavailable = append(report.Unavailable, fmt.Sprintf("%s state: %v", role, err))
				mu.Unlock()
				return
			}
			mu.Lock()
			states[role] = ns
			report.VersionSums[role] = ns.Frag2.VersionSum + ns.Frag3.VersionSum
			mu.Unlock()
		}()
	}
	wg.Wait()

	sort.Strings(report.Unavailable)

	central, hasCentral := states[config.RoleCentral]
	frag2, hasFrag2 := states[config.RoleFrag2]
	frag3, hasFrag3 := states[config.RoleFrag3]

	if hasCentral && hasFrag2 && hasFrag3 {
		if statuses[config.RoleCentral].RowCount != statuses[config.RoleFrag2].RowCount+statuses[config.RoleFrag3].RowCount {
			report.Mismatches = append(report.Mismatches, fmt.Sprintf(
				"row count mismatch: central=%d, frag2+frag3=%d",
				statuses[config.RoleCentral].RowCount,
				statuses[config.RoleFrag2].RowCount+statuses[config.RoleFrag3].RowCount,
			))
		}
	}
	if hasFrag2 && (frag2.Frag3.TotalCount > 0) {
		report.Mismatches = append(report.Mismatches,
			fmt.Sprintf("frag2 unexpectedly holds %d rows from months 7-12", frag2.Frag3.TotalCount))
	}
	if hasFrag3 && (frag3.Frag2.TotalCount > 0) {
		report.Mismatches = append(report.Mismatches,
			fmt.Sprintf("frag3 unexpectedly holds %d rows from months 1-6", frag3.Frag2.TotalCount))
	}
	if hasCentral && hasFrag2 {
		compareHalf(config.RoleFrag2, central.Frag2, frag2.Frag2, central.ChangedRows, frag2.ChangedRows, 1, 6, &report)
	}
	if hasCentral && hasFrag3 {
		compareHalf(config.RoleFrag3, central.Frag3, frag3.Frag3, central.ChangedRows, frag3.ChangedRows, 7, 12, &report)
	}

	sort.Strings(report.Mismatches)
	report.Converged = len(report.Mismatches) == 0 && len(report.Unavailable) == 0
	return report
}

func compareHalf(
	fragRole string,
	centralSum, fragSum HalfSummary,
	centralChanged, fragChanged []TripVersion,
	minMonth, maxMonth int,
	report *VerifyReport,
) {
	if centralSum.ActiveCount != fragSum.ActiveCount {
		report.Mismatches = append(report.Mismatches, fmt.Sprintf(
			"%s active row count mismatch: central=%d vs %s=%d",
			fragRole, centralSum.ActiveCount, fragRole, fragSum.ActiveCount))
	}
	if centralSum.TotalCount != fragSum.TotalCount {
		report.Mismatches = append(report.Mismatches, fmt.Sprintf(
			"%s total row count mismatch: central=%d vs %s=%d",
			fragRole, centralSum.TotalCount, fragRole, fragSum.TotalCount))
	}
	if centralSum.VersionSum != fragSum.VersionSum {
		report.Mismatches = append(report.Mismatches, fmt.Sprintf(
			"%s version sum mismatch: central=%d vs %s=%d",
			fragRole, centralSum.VersionSum, fragRole, fragSum.VersionSum))
	}
	if centralSum.Checksum != fragSum.Checksum {
		report.Mismatches = append(report.Mismatches, fmt.Sprintf(
			"%s content/version checksum mismatch: central=%d vs %s=%d",
			fragRole, centralSum.Checksum, fragRole, fragSum.Checksum))
	}

	cMap := indexByTrip(centralChanged, minMonth, maxMonth)
	fMap := indexByTrip(fragChanged, minMonth, maxMonth)
	seen := map[int64]bool{}
	for id := range cMap {
		seen[id] = true
	}
	for id := range fMap {
		seen[id] = true
	}
	for id := range seen {
		c, okC := cMap[id]
		f, okF := fMap[id]
		switch {
		case !okC:
			report.Mismatches = append(report.Mismatches,
				fmt.Sprintf("trip %d: missing on central, present on %s (v%d)", id, fragRole, f.Version))
		case !okF:
			report.Mismatches = append(report.Mismatches,
				fmt.Sprintf("trip %d: present on central (v%d), missing on %s", id, c.Version, fragRole))
		case c.Version != f.Version:
			report.Mismatches = append(report.Mismatches,
				fmt.Sprintf("trip %d: version mismatch (central=v%d vs %s=v%d)", id, c.Version, fragRole, f.Version))
		case c.Deleted != f.Deleted || c.FareAmount != f.FareAmount:
			report.Mismatches = append(report.Mismatches,
				fmt.Sprintf("trip %d: value mismatch at v%d (central deleted=%d fare=%.2f vs %s deleted=%d fare=%.2f)",
					id, c.Version, c.Deleted, c.FareAmount, fragRole, f.Deleted, f.FareAmount))
		}
	}
}

func indexByTrip(rows []TripVersion, minMonth, maxMonth int) map[int64]TripVersion {
	out := make(map[int64]TripVersion)
	for _, r := range rows {
		if r.PickupMonth >= minMonth && r.PickupMonth <= maxMonth {
			out[r.TripID] = r
		}
	}
	return out
}

func contains(items []string, prefix string) bool {
	for _, item := range items {
		if len(item) >= len(prefix) && item[:len(prefix)] == prefix {
			return true
		}
	}
	return false
}

func logEvent(events *eventlog.Log, kind, format string, args ...any) {
	if events != nil {
		events.Addf(kind, format, args...)
		return
	}
	eventlog.Default().Addf(kind, format, args...)
}
