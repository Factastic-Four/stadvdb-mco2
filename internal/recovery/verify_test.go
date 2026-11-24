package recovery

import (
	"errors"
	"strings"
	"testing"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/fragment"
	"stadvdb-mco2/internal/status"
)

const (
	frag2Month = 3
	frag3Month = 9
)

var errUnreachable = errors.New("unreachable")

func summary(active, total, versionSum int64, checksum uint64) FragmentSummary {
	return FragmentSummary{ActiveCount: active, TotalCount: total, VersionSum: versionSum, Checksum: checksum}
}

func snapshotOf(
	rowCount, pending int64, frag2Summary, frag3Summary FragmentSummary, changed ...TripVersion,
) nodeSnapshot {
	return nodeSnapshot{
		status: status.Status{RowCount: rowCount, PendingOutbox: pending},
		state: NodeState{
			Fragments:   map[string]FragmentSummary{fragment.Frag2: frag2Summary, fragment.Frag3: frag3Summary},
			ChangedRows: changed,
		},
	}
}

func convergedCluster() map[string]nodeSnapshot {
	frag2Summary, frag3Summary := summary(10, 10, 12, 111), summary(20, 20, 20, 222)
	return map[string]nodeSnapshot{
		config.RoleCentral: snapshotOf(30, 0, frag2Summary, frag3Summary),
		config.RoleFrag2:   snapshotOf(10, 0, frag2Summary, summary(0, 0, 0, 0)),
		config.RoleFrag3:   snapshotOf(20, 0, summary(0, 0, 0, 0), frag3Summary),
	}
}

func trip(tripID int64, month, version, deleted int, fare float64) TripVersion {
	return TripVersion{TripID: tripID, PickupMonth: month, Version: version, Deleted: deleted, FareAmount: fare}
}

func withChanged(cluster map[string]nodeSnapshot, role string, changed ...TripVersion) {
	snapshot := cluster[role]
	snapshot.state.ChangedRows = changed
	cluster[role] = snapshot
}

func assertMismatches(t *testing.T, got []string, wantParts ...string) {
	t.Helper()
	if len(got) != len(wantParts) {
		t.Fatalf("got %d mismatches %q, want %d containing %q", len(got), got, len(wantParts), wantParts)
	}
	for index, part := range wantParts {
		if !strings.Contains(got[index], part) {
			t.Errorf("mismatch %d is %q, want it to contain %q", index, got[index], part)
		}
	}
}

func TestGivenConvergedCluster_WhenComparing_ThenThereAreNoMismatches(t *testing.T) {
	assertMismatches(t, compareNodes(convergedCluster()))
}

func TestGivenConvergedCluster_WhenTheSameTripChangedEverywhere_ThenThereAreNoMismatches(t *testing.T) {
	cluster := convergedCluster()
	changed := trip(5, frag2Month, 2, 0, 40)
	withChanged(cluster, config.RoleCentral, changed)
	withChanged(cluster, config.RoleFrag2, changed)

	assertMismatches(t, compareNodes(cluster))
}

func TestGivenCentralRowCountDiffersFromFragments_WhenComparing_ThenTheCountsAreReported(t *testing.T) {
	cluster := convergedCluster()
	central := cluster[config.RoleCentral]
	central.status.RowCount = 31
	cluster[config.RoleCentral] = central

	assertMismatches(t, compareNodes(cluster), "row count mismatch: central=31, frag2+frag3=30")
}

func TestGivenPendingOutboxRows_WhenComparing_ThenTheNodeIsReportedAsNotDrained(t *testing.T) {
	cluster := convergedCluster()
	frag3 := cluster[config.RoleFrag3]
	frag3.status.PendingOutbox = 3
	cluster[config.RoleFrag3] = frag3

	assertMismatches(t, compareNodes(cluster), "frag3 has 3 pending outbox entries")
}

func TestGivenFragmentSummaryDiffers_WhenComparing_ThenEveryDifferingAspectIsReported(t *testing.T) {
	cluster := convergedCluster()
	frag2 := cluster[config.RoleFrag2]
	frag2.state.Fragments[fragment.Frag2] = summary(9, 11, 13, 999)
	cluster[config.RoleFrag2] = frag2

	assertMismatches(t, compareNodes(cluster),
		"frag2 active row count mismatch: central=10 vs frag2=9",
		"frag2 content/version checksum mismatch: central=111 vs frag2=999",
		"frag2 total row count mismatch: central=10 vs frag2=11",
		"frag2 version sum mismatch: central=12 vs frag2=13",
	)
}

func TestGivenFragmentHoldsAnotherFragmentsRows_WhenComparing_ThenItIsReported(t *testing.T) {
	cluster := convergedCluster()
	frag2 := cluster[config.RoleFrag2]
	frag2.state.Fragments[fragment.Frag3] = summary(5, 5, 5, 1)
	cluster[config.RoleFrag2] = frag2

	assertMismatches(t, compareNodes(cluster), "frag2 unexpectedly holds 5 rows that belong to frag3")
}

func TestGivenTripChangedOnlyOnCentral_WhenComparing_ThenItIsReportedAsNotChangedOnTheOwner(t *testing.T) {
	cluster := convergedCluster()
	withChanged(cluster, config.RoleCentral, trip(7, frag2Month, 2, 0, 40))

	assertMismatches(t, compareNodes(cluster), "trip 7: changed on central (v2) but not on frag2")
}

func TestGivenTripChangedOnlyOnTheOwner_WhenComparing_ThenItIsReportedAsNotChangedOnCentral(t *testing.T) {
	cluster := convergedCluster()
	withChanged(cluster, config.RoleFrag3, trip(8, frag3Month, 3, 0, 40))

	assertMismatches(t, compareNodes(cluster), "trip 8: changed on frag3 (v3) but not on central")
}

func TestGivenTripVersionsDiffer_WhenComparing_ThenAVersionMismatchIsReported(t *testing.T) {
	cluster := convergedCluster()
	withChanged(cluster, config.RoleCentral, trip(9, frag2Month, 3, 0, 40))
	withChanged(cluster, config.RoleFrag2, trip(9, frag2Month, 2, 0, 40))

	assertMismatches(t, compareNodes(cluster), "trip 9: version mismatch (central=v3 vs frag2=v2)")
}

func TestGivenSameVersionButOtherFareOrDeletedFlag_WhenComparing_ThenAValueMismatchIsReported(t *testing.T) {
	cluster := convergedCluster()
	withChanged(cluster, config.RoleCentral, trip(10, frag2Month, 2, 0, 40), trip(11, frag2Month, 2, 1, 40))
	withChanged(cluster, config.RoleFrag2, trip(10, frag2Month, 2, 0, 35), trip(11, frag2Month, 2, 0, 40))

	assertMismatches(t, compareNodes(cluster),
		"trip 10: value mismatch at v2 (central deleted=0 fare=40.00 vs frag2 deleted=0 fare=35.00)",
		"trip 11: value mismatch at v2 (central deleted=1 fare=40.00 vs frag2 deleted=0 fare=40.00)",
	)
}

func TestGivenTripOfAnotherFragment_WhenComparingOneFragment_ThenItIsIgnoredThere(t *testing.T) {
	cluster := convergedCluster()
	delete(cluster, config.RoleFrag3)
	withChanged(cluster, config.RoleCentral, trip(12, frag3Month, 2, 0, 40))

	assertMismatches(t, compareNodes(cluster))
}

func TestGivenTooManyChangedRows_WhenComparing_ThenOnlyTheSummariesAreCompared(t *testing.T) {
	cluster := convergedCluster()
	withChanged(cluster, config.RoleCentral, trip(13, frag2Month, 2, 0, 40))
	central := cluster[config.RoleCentral]
	central.state.ChangedRowsTruncated = true
	cluster[config.RoleCentral] = central

	assertMismatches(t, compareNodes(cluster))
}

func TestGivenTooManyChangedRows_WhenSummariesDiffer_ThenTheyAreStillReported(t *testing.T) {
	cluster := convergedCluster()
	frag3 := cluster[config.RoleFrag3]
	frag3.state.ChangedRowsTruncated = true
	frag3.state.Fragments[fragment.Frag3] = summary(20, 20, 21, 222)
	cluster[config.RoleFrag3] = frag3

	assertMismatches(t, compareNodes(cluster), "frag3 version sum mismatch: central=20 vs frag3=21")
}

func TestGivenMissingNode_WhenComparing_ThenItIsSkippedWithoutFalseRowCountMismatch(t *testing.T) {
	cluster := convergedCluster()
	delete(cluster, config.RoleFrag2)

	assertMismatches(t, compareNodes(cluster))
}

func TestGivenSeveralDifferences_WhenComparing_ThenMismatchesAreSortedForStableOutput(t *testing.T) {
	cluster := convergedCluster()
	withChanged(cluster, config.RoleCentral, trip(20, frag2Month, 2, 0, 1), trip(15, frag2Month, 2, 0, 1))

	got := compareNodes(cluster)

	if len(got) != 2 || !strings.HasPrefix(got[0], "trip 15") || !strings.HasPrefix(got[1], "trip 20") {
		t.Errorf("got %q, want trip 15 before trip 20", got)
	}
}

func TestGivenNodeStatuses_WhenCheckingForProblems_ThenOnlyUnusableNodesAreReported(t *testing.T) {
	cases := []struct {
		name   string
		status status.Status
		err    error
		want   string
	}{
		{"healthy node", status.Status{Up: true, DBOK: true}, nil, ""},
		{"request failed", status.Status{}, errUnreachable, "frag2: unreachable"},
		{"node is down", status.Status{Up: false, DBOK: true}, nil, "frag2: down"},
		{"database error", status.Status{Up: true, DBOK: false, Error: "boom"}, nil, "frag2: db error: boom"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := statusProblem("frag2", testCase.status, testCase.err); got != testCase.want {
				t.Errorf("got %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestGivenVerifyResults_WhenCountingCleanChecks_ThenAFailureResetsTheStreak(t *testing.T) {
	streak := nextCleanChecks(0, true)
	streak = nextCleanChecks(streak, true)
	if streak != requiredCleanChecks {
		t.Errorf("two clean checks gave %d, want %d", streak, requiredCleanChecks)
	}
	if reset := nextCleanChecks(streak, false); reset != 0 {
		t.Errorf("a failed check gave %d, want 0", reset)
	}
}

func TestGivenUnavailableNodes_WhenLookingForCentral_ThenOnlyCentralCounts(t *testing.T) {
	if !centralUnavailable(VerifyReport{Unavailable: []string{"central: down"}}) {
		t.Error("central down should be detected")
	}
	if centralUnavailable(VerifyReport{Unavailable: []string{"frag2: down", "frag3 state: boom"}}) {
		t.Error("fragments down must not count as central down")
	}
}

func TestGivenNodeRole_WhenListingPeers_ThenCentralAsksFragmentsAndFragmentsAskCentral(t *testing.T) {
	if got := peerRolesOf(config.RoleCentral); len(got) != 2 || got[0] != config.RoleFrag2 || got[1] != config.RoleFrag3 {
		t.Errorf("central peers %v, want frag2 and frag3", got)
	}
	if got := peerRolesOf(config.RoleFrag2); len(got) != 1 || got[0] != config.RoleCentral {
		t.Errorf("frag2 peers %v, want only central", got)
	}
}

func TestGivenNodeState_WhenSummingVersions_ThenEveryFragmentIsIncluded(t *testing.T) {
	state := NodeState{Fragments: map[string]FragmentSummary{
		fragment.Frag2: {VersionSum: 5}, fragment.Frag3: {VersionSum: 7},
	}}
	if got := state.versionSum(); got != 12 {
		t.Errorf("got %d, want 12", got)
	}
}
