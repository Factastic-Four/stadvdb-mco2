// Package recovery brings a node back in sync after it was down and verifies
// that row counts and versions match across the cluster.
package recovery

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/fragment"
	"stadvdb-mco2/internal/peer"
	"stadvdb-mco2/internal/replication"
	"stadvdb-mco2/internal/txn"
)

const (
	overallTimeout       = 30 * time.Second
	recoveryWaitTimeout  = 15 * time.Second
	recoveryPollInterval = 250 * time.Millisecond
	stateQueryTimeout    = 5 * time.Second
	maxChangedRows       = 5000
	requiredCleanChecks  = 2
	statePath            = "/internal/state"
	flushPath            = "/internal/flush"

	summaryQueryTemplate = `
		SELECT
			CAST(COALESCE(SUM(CASE WHEN deleted = 0 THEN 1 ELSE 0 END), 0) AS SIGNED),
			COUNT(*),
			CAST(COALESCE(SUM(version), 0) AS SIGNED),
			COALESCE(BIT_XOR(CRC32(CONCAT_WS(':',
				trip_id, taxi_type, DATE_FORMAT(pickup_datetime, '%%Y-%%m-%%d %%H:%%i:%%s'),
				pu_location_id, fare_amount, pickup_month, version, deleted
			))), 0)
		FROM trips
		WHERE pickup_month IN (%s)
	`
	changedRowsQuery = `
		SELECT trip_id, version, deleted, fare_amount, pickup_month
		FROM trips
		WHERE version > 1 OR deleted = 1 OR trip_id >= ?
		ORDER BY trip_id
		LIMIT ?
	`
)

var (
	clusterRoles  = []string{config.RoleCentral, config.RoleFrag2, config.RoleFrag3}
	fragmentRoles = []string{fragment.Frag2, fragment.Frag3}
)

// FragmentSummary holds row counts, the version sum and a content/version checksum
// for the rows of one fragment's months.
type FragmentSummary struct {
	ActiveCount int64  `json:"active_count"`
	TotalCount  int64  `json:"total_count"`
	VersionSum  int64  `json:"version_sum"`
	Checksum    uint64 `json:"checksum"`
}

// TripVersion captures the version and key state of a changed, deleted or newly inserted trip.
type TripVersion struct {
	TripID      int64   `json:"trip_id"`
	Version     int     `json:"version"`
	Deleted     int     `json:"deleted"`
	FareAmount  float64 `json:"fare_amount"`
	PickupMonth int     `json:"pickup_month"`
}

// NodeState is returned by GET /internal/state for cluster-wide verification.
// ChangedRowsTruncated is true when more than maxChangedRows rows qualified, in which
// case only the summaries are comparable.
type NodeState struct {
	Role                 string                     `json:"role"`
	Fragments            map[string]FragmentSummary `json:"fragments"`
	ChangedRows          []TripVersion              `json:"changed_rows,omitempty"`
	ChangedRowsTruncated bool                       `json:"changed_rows_truncated,omitempty"`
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

// InspectState queries the local node's per-fragment summaries and changed trip versions.
func InspectState(ctx context.Context, database *sql.DB, role string) (NodeState, error) {
	ctx, cancel := context.WithTimeout(ctx, stateQueryTimeout)
	defer cancel()

	state := NodeState{Role: role, Fragments: make(map[string]FragmentSummary, len(fragmentRoles))}
	for _, fragmentRole := range fragmentRoles {
		summary, err := queryFragmentSummary(ctx, database, fragmentRole)
		if err != nil {
			return NodeState{}, fmt.Errorf("%s summary: %w", fragmentRole, err)
		}
		state.Fragments[fragmentRole] = summary
	}
	changed, err := queryChangedRows(ctx, database)
	if err != nil {
		return NodeState{}, fmt.Errorf("changed rows: %w", err)
	}
	state.ChangedRowsTruncated = len(changed) > maxChangedRows
	state.ChangedRows = changed[:min(len(changed), maxChangedRows)]
	return state, nil
}

func queryFragmentSummary(
	ctx context.Context, database *sql.DB, fragmentRole string,
) (FragmentSummary, error) {
	months := fragment.MonthsOf(fragmentRole)
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(months)), ",")
	arguments := make([]any, len(months))
	for index, month := range months {
		arguments[index] = month
	}
	var summary FragmentSummary
	err := database.QueryRowContext(ctx, fmt.Sprintf(summaryQueryTemplate, placeholders), arguments...).
		Scan(&summary.ActiveCount, &summary.TotalCount, &summary.VersionSum, &summary.Checksum)
	return summary, err
}

// queryChangedRows returns up to maxChangedRows+1 rows so the caller can tell truncation.
func queryChangedRows(ctx context.Context, database *sql.DB) ([]TripVersion, error) {
	rows, err := database.QueryContext(ctx, changedRowsQuery, txn.TripIDRangeSize, maxChangedRows+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var changed []TripVersion
	for rows.Next() {
		var trip TripVersion
		if err := rows.Scan(
			&trip.TripID, &trip.Version, &trip.Deleted, &trip.FareAmount, &trip.PickupMonth,
		); err != nil {
			return nil, err
		}
		changed = append(changed, trip)
	}
	return changed, rows.Err()
}

// Recover wakes peers to replay missed changes to this node, flushes this node's
// own outbox, waits for reachable outboxes to empty, and verifies convergence.
// It gives up after overallTimeout.
func Recover(
	ctx context.Context, cfg config.Config, peers *peer.Client, events *eventlog.Log,
) VerifyReport {
	ctx, cancel := context.WithTimeout(ctx, overallTimeout)
	defer cancel()

	if peers == nil {
		peers = peer.NewClient(cfg)
	}

	logEvent(events, "recovery started for %s", cfg.Role)
	askPeersToFlush(ctx, cfg.Role, peers, events)
	replication.FlushAll()

	report := waitAndVerify(ctx, cfg.Role, peers)
	if report.Converged {
		logEvent(events, "recovery complete and verified: central=%d frag2=%d frag3=%d",
			report.RowCounts[config.RoleCentral], report.RowCounts[config.RoleFrag2],
			report.RowCounts[config.RoleFrag3])

		return report
	}

	logEvent(events, "recovery finished (mismatches=%d, unavailable=%d): %v %v",
		len(report.Mismatches), len(report.Unavailable), report.Mismatches, report.Unavailable)

	return report
}

func askPeersToFlush(ctx context.Context, selfRole string, peers *peer.Client, events *eventlog.Log) {
	for _, peerRole := range peerRolesOf(selfRole) {
		path := flushPath + "?target=" + selfRole
		if err := peers.Do(ctx, peerRole, http.MethodPost, path, nil, nil); err != nil {
			logEvent(events, "peer %s unreachable during recovery: %v", peerRole, err)
			continue
		}

		logEvent(events, "asked %s to flush missed changes", peerRole)
	}
}

func peerRolesOf(role string) []string {
	if role == config.RoleCentral {
		return []string{config.RoleFrag2, config.RoleFrag3}
	}
	return []string{config.RoleCentral}
}

// waitAndVerify polls Verify until it is converged twice in a row (ALGORITHMS B.3),
// the deadline passes, or a fragment sees that Central is down.
func waitAndVerify(ctx context.Context, selfRole string, peers *peer.Client) VerifyReport {
	deadline := time.Now().Add(recoveryWaitTimeout)
	cleanChecks := 0

	for {
		report := Verify(ctx, peers)
		cleanChecks = nextCleanChecks(cleanChecks, report.Converged)

		if cleanChecks >= requiredCleanChecks || time.Now().After(deadline) {
			return report
		}
		if selfRole != config.RoleCentral && centralUnavailable(report) {
			return report
		}

		select {
		case <-ctx.Done():
			return report
		case <-time.After(recoveryPollInterval):
		}
	}
}

func nextCleanChecks(current int, converged bool) int {
	if converged {
		return current + 1
	}
	return 0
}

func centralUnavailable(report VerifyReport) bool {
	for _, problem := range report.Unavailable {
		if strings.HasPrefix(problem, config.RoleCentral) {
			return true
		}
	}
	return false
}

func logEvent(events *eventlog.Log, format string, args ...any) {
	if events == nil {
		events = eventlog.Default()
	}
	events.Addf(eventlog.KindRecovery, format, args...)
}
