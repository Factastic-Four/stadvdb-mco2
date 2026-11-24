package recovery

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"sync"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/fragment"
	"stadvdb-mco2/internal/peer"
	"stadvdb-mco2/internal/status"
)

type nodeSnapshot struct {
	status status.Status
	state  NodeState
}

type snapshotResult struct {
	snapshot nodeSnapshot
	problem  string
}

// Verify checks pending outbox counts, row counts, version sums, checksums and
// changed trip versions across central, frag2 and frag3.
func Verify(ctx context.Context, peers *peer.Client) VerifyReport {
	snapshots, unavailable := collectSnapshots(ctx, peers)
	report := VerifyReport{
		RowCounts:     map[string]int64{},
		PendingOutbox: map[string]int64{},
		VersionSums:   map[string]int64{},
		Unavailable:   unavailable,
		Mismatches:    compareNodes(snapshots),
	}
	for role, snapshot := range snapshots {
		report.RowCounts[role] = snapshot.status.RowCount
		report.PendingOutbox[role] = snapshot.status.PendingOutbox
		report.VersionSums[role] = snapshot.state.versionSum()
	}
	report.Converged = len(report.Mismatches) == 0 && len(report.Unavailable) == 0
	return report
}

func (state NodeState) versionSum() int64 {
	var total int64
	for _, summary := range state.Fragments {
		total += summary.VersionSum
	}
	return total
}

func collectSnapshots(ctx context.Context, peers *peer.Client) (map[string]nodeSnapshot, []string) {
	results := make([]snapshotResult, len(clusterRoles))
	var workers sync.WaitGroup
	for index, role := range clusterRoles {
		workers.Add(1)
		go func() {
			defer workers.Done()
			results[index] = fetchSnapshot(ctx, peers, role)
		}()
	}
	workers.Wait()

	snapshots := make(map[string]nodeSnapshot, len(clusterRoles))
	var unavailable []string
	for index, role := range clusterRoles {
		if results[index].problem != "" {
			unavailable = append(unavailable, results[index].problem)
			continue
		}
		snapshots[role] = results[index].snapshot
	}
	sort.Strings(unavailable)
	return snapshots, unavailable
}

func fetchSnapshot(ctx context.Context, peers *peer.Client, role string) snapshotResult {
	nodeStatus, err := peers.Status(ctx, role)
	if problem := statusProblem(role, nodeStatus, err); problem != "" {
		return snapshotResult{problem: problem}
	}
	var state NodeState
	if err := peers.Do(ctx, role, http.MethodGet, statePath, nil, &state); err != nil {
		return snapshotResult{problem: fmt.Sprintf("%s state: %v", role, err)}
	}
	return snapshotResult{snapshot: nodeSnapshot{status: nodeStatus, state: state}}
}

func statusProblem(role string, nodeStatus status.Status, err error) string {
	switch {
	case err != nil:
		return fmt.Sprintf("%s: %v", role, err)
	case !nodeStatus.Up:
		return fmt.Sprintf("%s: down", role)
	case !nodeStatus.DBOK:
		return fmt.Sprintf("%s: db error: %s", role, nodeStatus.Error)
	}
	return ""
}

// compareNodes lists every difference between the snapshots, sorted. A node with
// no snapshot is skipped, because Verify reports it as unavailable.
func compareNodes(snapshots map[string]nodeSnapshot) []string {
	mismatches := pendingOutboxMismatches(snapshots)
	mismatches = append(mismatches, rowCountMismatches(snapshots)...)
	mismatches = append(mismatches, foreignRowMismatches(snapshots)...)

	central, hasCentral := snapshots[config.RoleCentral]
	for _, fragmentRole := range fragmentRoles {
		holder, hasHolder := snapshots[fragmentRole]
		if hasCentral && hasHolder {
			mismatches = append(mismatches, compareFragment(fragmentRole, central, holder)...)
		}
	}
	sort.Strings(mismatches)
	return mismatches
}

func pendingOutboxMismatches(snapshots map[string]nodeSnapshot) []string {
	var mismatches []string
	for _, role := range clusterRoles {
		snapshot, ok := snapshots[role]
		if ok && snapshot.status.PendingOutbox > 0 {
			mismatches = append(mismatches,
				fmt.Sprintf("%s has %d pending outbox entries", role, snapshot.status.PendingOutbox))
		}
	}
	return mismatches
}

func rowCountMismatches(snapshots map[string]nodeSnapshot) []string {
	central, hasCentral := snapshots[config.RoleCentral]
	frag2, hasFrag2 := snapshots[fragment.Frag2]
	frag3, hasFrag3 := snapshots[fragment.Frag3]
	if !hasCentral || !hasFrag2 || !hasFrag3 {
		return nil
	}
	fragmentRows := frag2.status.RowCount + frag3.status.RowCount
	if central.status.RowCount == fragmentRows {
		return nil
	}
	return []string{fmt.Sprintf("row count mismatch: central=%d, frag2+frag3=%d",
		central.status.RowCount, fragmentRows)}
}

// foreignRowMismatches reports a fragment that holds rows of another fragment's months.
func foreignRowMismatches(snapshots map[string]nodeSnapshot) []string {
	var mismatches []string
	for _, holderRole := range fragmentRoles {
		holder, ok := snapshots[holderRole]
		if !ok {
			continue
		}
		for _, ownerRole := range fragmentRoles {
			foreign := holder.state.Fragments[ownerRole].TotalCount
			if ownerRole != holderRole && foreign > 0 {
				mismatches = append(mismatches, fmt.Sprintf(
					"%s unexpectedly holds %d rows that belong to %s", holderRole, foreign, ownerRole))
			}
		}
	}
	return mismatches
}

func compareFragment(fragmentRole string, central, holder nodeSnapshot) []string {
	mismatches := compareSummaries(
		fragmentRole, central.state.Fragments[fragmentRole], holder.state.Fragments[fragmentRole])
	if central.state.ChangedRowsTruncated || holder.state.ChangedRowsTruncated {
		return mismatches
	}
	return append(mismatches,
		compareChangedRows(fragmentRole, central.state.ChangedRows, holder.state.ChangedRows)...)
}

func compareSummaries(fragmentRole string, central, holder FragmentSummary) []string {
	checks := []struct {
		label        string
		centralValue int64
		holderValue  int64
	}{
		{"active row count", central.ActiveCount, holder.ActiveCount},
		{"total row count", central.TotalCount, holder.TotalCount},
		{"version sum", central.VersionSum, holder.VersionSum},
		{"content/version checksum", int64(central.Checksum), int64(holder.Checksum)},
	}
	var mismatches []string
	for _, check := range checks {
		if check.centralValue != check.holderValue {
			mismatches = append(mismatches, fmt.Sprintf("%s %s mismatch: central=%d vs %s=%d",
				fragmentRole, check.label, check.centralValue, fragmentRole, check.holderValue))
		}
	}
	return mismatches
}

func compareChangedRows(fragmentRole string, central, holder []TripVersion) []string {
	centralByID := changedInFragment(central, fragmentRole)
	holderByID := changedInFragment(holder, fragmentRole)

	var mismatches []string
	for _, tripID := range sortedUnion(centralByID, holderByID) {
		centralTrip, onCentral := centralByID[tripID]
		holderTrip, onHolder := holderByID[tripID]
		if mismatch := describeDifference(fragmentRole, tripID, centralTrip, onCentral, holderTrip, onHolder); mismatch != "" {
			mismatches = append(mismatches, mismatch)
		}
	}
	return mismatches
}

func describeDifference(
	fragmentRole string, tripID int64, central TripVersion, onCentral bool, holder TripVersion,
	onHolder bool,
) string {
	switch {
	case !onCentral:
		return fmt.Sprintf("trip %d: changed on %s (v%d) but not on central",
			tripID, fragmentRole, holder.Version)
	case !onHolder:
		return fmt.Sprintf("trip %d: changed on central (v%d) but not on %s",
			tripID, central.Version, fragmentRole)
	case central.Version != holder.Version:
		return fmt.Sprintf("trip %d: version mismatch (central=v%d vs %s=v%d)",
			tripID, central.Version, fragmentRole, holder.Version)
	case central.Deleted != holder.Deleted || central.FareAmount != holder.FareAmount:
		return fmt.Sprintf("trip %d: value mismatch at v%d (central deleted=%d fare=%.2f vs %s deleted=%d fare=%.2f)",
			tripID, central.Version, central.Deleted, central.FareAmount,
			fragmentRole, holder.Deleted, holder.FareAmount)
	}
	return ""
}

func changedInFragment(trips []TripVersion, fragmentRole string) map[int64]TripVersion {
	byID := make(map[int64]TripVersion, len(trips))
	for _, trip := range trips {
		owner, err := fragment.Owner(fragment.Row{PickupMonth: trip.PickupMonth})
		if err == nil && owner == fragmentRole {
			byID[trip.TripID] = trip
		}
	}
	return byID
}

func sortedUnion(left, right map[int64]TripVersion) []int64 {
	seen := make(map[int64]bool, len(left)+len(right))
	var tripIDs []int64
	for _, side := range []map[int64]TripVersion{left, right} {
		for tripID := range side {
			if !seen[tripID] {
				seen[tripID] = true
				tripIDs = append(tripIDs, tripID)
			}
		}
	}
	sort.Slice(tripIDs, func(first, second int) bool { return tripIDs[first] < tripIDs[second] })
	return tripIDs
}
