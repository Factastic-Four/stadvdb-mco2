package harness

import (
	"context"
	"fmt"
	"net/http"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/fragment"
)

type ConvergenceReport struct {
	Converged  bool
	Mismatches []string
	RowCounts  map[string]int64
	Versions   map[string]map[int64]int
}

type nodeRow struct {
	role     string
	trip     *Trip
	missing  bool
	problem  string
	response Response
}

func (r nodeRow) present() bool { return r.trip != nil }

func (r nodeRow) usable() bool { return r.problem == "" }

func Converge(ctx context.Context, env Env, tripIDs []int64) ConvergenceReport {
	report := ConvergenceReport{
		RowCounts: map[string]int64{},
		Versions:  map[string]map[int64]int{},
	}
	checkCounts(ctx, env, &report)
	for _, tripID := range tripIDs {
		checkTrip(ctx, env, tripID, &report)
	}
	report.Converged = len(report.Mismatches) == 0
	return report
}

func (r *ConvergenceReport) add(format string, args ...any) {
	r.Mismatches = append(r.Mismatches, fmt.Sprintf(format, args...))
}

func checkCounts(ctx context.Context, env Env, report *ConvergenceReport) {
	complete := true
	for _, role := range Roles {
		nodeURL, err := env.URL(role)
		if err != nil {
			report.add("%s: %v", role, err)
			complete = false
			continue
		}
		result, response := env.Client.Status(ctx, nodeURL)
		if problem := statusProblem(result.Up, response); problem != "" {
			report.add("%s %s", role, problem)
			complete = false
			continue
		}
		report.RowCounts[role] = result.RowCount
	}
	if complete {
		compareCounts(report)
	}
}

func statusProblem(up bool, response Response) string {
	switch {
	case response.Unreachable:
		return "is unreachable: " + response.Error
	case response.Err() != nil:
		return "could not report its status: " + response.Error
	case !up:
		return "is DOWN, so its row count is unavailable"
	}
	return ""
}

func compareCounts(report *ConvergenceReport) {
	central := report.RowCounts[config.RoleCentral]
	parts := report.RowCounts[config.RoleFrag2] + report.RowCounts[config.RoleFrag3]
	if central != parts {
		report.add("row counts differ: central=%d but frag2+frag3=%d", central, parts)
	}
}

func fetchRow(ctx context.Context, env Env, role string, tripID int64) nodeRow {
	row := nodeRow{role: role}
	nodeURL, err := env.URL(role)
	if err != nil {
		row.problem = err.Error()
		return row
	}
	row.response = env.Client.GetTrip(ctx, nodeURL, tripID)
	switch {
	case row.response.StatusCode == http.StatusNotFound:
		row.missing = true
	case row.response.Unreachable:
		row.problem = "is unreachable: " + row.response.Error
	case row.response.Err() != nil:
		row.problem = fmt.Sprintf("answered %d: %s", row.response.StatusCode, row.response.Error)
	default:
		row.trip = row.response.Body.Trip
	}
	if row.usable() && !row.missing && row.trip == nil {
		row.problem = "answered without a trip"
	}
	return row
}

func checkTrip(ctx context.Context, env Env, tripID int64, report *ConvergenceReport) {
	rows := map[string]nodeRow{}
	for _, role := range Roles {
		row := fetchRow(ctx, env, role, tripID)
		rows[role] = row
		if !row.usable() {
			report.add("trip %d: %s %s", tripID, role, row.problem)
		}
		recordVersion(report, row, tripID)
	}
	compareRows(rows, tripID, report)
}

func recordVersion(report *ConvergenceReport, row nodeRow, tripID int64) {
	if !row.present() {
		return
	}
	if report.Versions[row.role] == nil {
		report.Versions[row.role] = map[int64]int{}
	}
	report.Versions[row.role][tripID] = row.trip.Version
}

func owningRole(rows map[string]nodeRow) (string, error) {
	for _, role := range Roles {
		if rows[role].present() {
			return fragment.Owner(fragment.Row{PickupMonth: rows[role].trip.PickupMonth})
		}
	}
	return "", nil
}

func compareRows(rows map[string]nodeRow, tripID int64, report *ConvergenceReport) {
	for _, role := range Roles {
		if !rows[role].usable() {
			return
		}
	}
	owner, err := owningRole(rows)
	if err != nil {
		report.add("trip %d: %v", tripID, err)
		return
	}
	if owner == "" {
		return
	}
	compareWithCentral(rows, owner, tripID, report)
}

func compareWithCentral(
	rows map[string]nodeRow, owner string, tripID int64, report *ConvergenceReport,
) {
	central := rows[config.RoleCentral]
	for _, role := range []string{config.RoleFrag2, config.RoleFrag3} {
		if role != owner && rows[role].present() {
			report.add("trip %d: also on %s, which does not own it", tripID, role)
		}
	}
	switch {
	case !central.present():
		report.add("trip %d: missing on central but present on %s", tripID, owner)
	case !rows[owner].present():
		report.add("trip %d: missing on %s, the owning fragment", tripID, owner)
	default:
		for _, diff := range diffTrips(*central.trip, *rows[owner].trip) {
			report.add("trip %d: central and %s differ in %s", tripID, owner, diff)
		}
	}
}

func diffTrips(a, b Trip) []string {
	var diffs []string
	checks := []struct {
		name  string
		equal bool
		left  any
		right any
	}{
		{"taxi_type", a.TaxiType == b.TaxiType, a.TaxiType, b.TaxiType},
		{"pickup_datetime", a.PickupDatetime == b.PickupDatetime, a.PickupDatetime, b.PickupDatetime},
		{"pu_location_id", a.PULocationID == b.PULocationID, a.PULocationID, b.PULocationID},
		{"fare_amount", a.FareAmount == b.FareAmount, a.FareAmount, b.FareAmount},
		{"pickup_month", a.PickupMonth == b.PickupMonth, a.PickupMonth, b.PickupMonth},
		{"version", a.Version == b.Version, a.Version, b.Version},
	}
	for _, check := range checks {
		if !check.equal {
			diffs = append(diffs, fmt.Sprintf("%s (%v vs %v)", check.name, check.left, check.right))
		}
	}
	return diffs
}
