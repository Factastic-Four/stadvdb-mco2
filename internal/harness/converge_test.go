package harness

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"context"
)

type fakeNode struct {
	trips      map[int64]Trip
	rowCount   int64
	statusCode int
	down       bool
}

func (n *fakeNode) handler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/status" {
		n.writeStatus(w)
		return
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/internal/trips/"), 10, 64)
	trip, found := n.trips[id]
	if err != nil || !found {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"error":"not found"}`)
		return
	}
	json.NewEncoder(w).Encode(Body{Trip: &trip, Version: trip.Version})
}

func (n *fakeNode) writeStatus(w http.ResponseWriter) {
	if n.statusCode != 0 {
		w.WriteHeader(n.statusCode)
		fmt.Fprint(w, `{"error":"broken"}`)
		return
	}
	fmt.Fprintf(w, `{"up":%v,"db_ok":true,"row_count":%d}`, !n.down, n.rowCount)
}

func startNode(t *testing.T, node *fakeNode) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(node.handler))
	t.Cleanup(server.Close)
	return server.URL
}

func sampleTrip(id int64, month, version int, fare float64) Trip {
	return Trip{
		TripID: id, TaxiType: 1, PickupDatetime: "2025-01-02 03:04:05", PULocationID: 9,
		FareAmount: fare, PickupMonth: month, Version: version,
		UpdatedAt: time.Now().String(),
	}
}

type cluster struct {
	central, frag2, frag3 *fakeNode
	env                   Env
}

func newCluster(t *testing.T) *cluster {
	t.Helper()
	c := &cluster{
		central: &fakeNode{trips: map[int64]Trip{}, rowCount: 100},
		frag2:   &fakeNode{trips: map[int64]Trip{}, rowCount: 60},
		frag3:   &fakeNode{trips: map[int64]Trip{}, rowCount: 40},
	}
	c.env = Env{
		CentralURL: startNode(t, c.central), Frag2URL: startNode(t, c.frag2),
		Frag3URL: startNode(t, c.frag3), Client: newTestClient(),
	}
	return c
}

func (c *cluster) put(id int64, month, version int, fare float64, nodes ...*fakeNode) {
	for _, node := range nodes {
		node.trips[id] = sampleTrip(id, month, version, fare)
	}
}

func joinedMismatches(report ConvergenceReport) string {
	return strings.Join(report.Mismatches, "\n")
}

func TestConvergeMatchingCluster(t *testing.T) {
	c := newCluster(t)
	c.put(5, 3, 2, 10.5, c.central, c.frag2)
	c.put(6, 9, 4, 7.25, c.central, c.frag3)
	report := Converge(context.Background(), c.env, []int64{5, 6})
	if !report.Converged || len(report.Mismatches) != 0 {
		t.Fatalf("expected convergence, got %v", report.Mismatches)
	}
	if report.RowCounts["central"] != 100 || report.Versions["frag2"][5] != 2 ||
		report.Versions["frag3"][6] != 4 || report.Versions["central"][6] != 4 {
		t.Errorf("counts or versions were not recorded: %+v", report)
	}
}

func TestConvergeReportsADeliberateMismatch(t *testing.T) {
	c := newCluster(t)
	c.put(5, 3, 2, 10.5, c.central)
	c.put(5, 3, 1, 99, c.frag2)
	report := Converge(context.Background(), c.env, []int64{5})
	text := joinedMismatches(report)
	if report.Converged || !strings.Contains(text, "differ in fare_amount (10.5 vs 99)") ||
		!strings.Contains(text, "differ in version (2 vs 1)") {
		t.Errorf("got converged=%v %v", report.Converged, report.Mismatches)
	}
}

func TestConvergeEveryColumnIsCompared(t *testing.T) {
	c := newCluster(t)
	c.put(5, 3, 2, 10.5, c.central)
	other := sampleTrip(5, 3, 2, 10.5)
	other.TaxiType, other.PickupDatetime, other.PULocationID = 2, "2025-01-02 03:04:06", 11
	c.frag2.trips[5] = other
	text := joinedMismatches(Converge(context.Background(), c.env, []int64{5}))
	for _, column := range []string{"taxi_type", "pickup_datetime", "pu_location_id"} {
		if !strings.Contains(text, column) {
			t.Errorf("%s was not compared: %s", column, text)
		}
	}
}

func TestConvergeIgnoresUpdatedAt(t *testing.T) {
	c := newCluster(t)
	c.put(5, 3, 2, 10.5, c.central, c.frag2)
	later := c.frag2.trips[5]
	later.UpdatedAt = "a different moment"
	c.frag2.trips[5] = later
	if report := Converge(context.Background(), c.env, []int64{5}); !report.Converged {
		t.Errorf("updated_at differs by design: %v", report.Mismatches)
	}
}

func TestConvergeMissingAndMisplacedRows(t *testing.T) {
	c := newCluster(t)
	c.put(5, 3, 1, 1, c.central)
	c.put(6, 9, 1, 1, c.central, c.frag3, c.frag2)
	c.put(7, 4, 1, 1, c.frag2)
	text := joinedMismatches(Converge(context.Background(), c.env, []int64{5, 6, 7}))
	for _, want := range []string{
		"trip 5: missing on frag2, the owning fragment",
		"trip 6: also on frag2, which does not own it",
		"trip 7: missing on central but present on frag2",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}

func TestConvergeDeletedEverywhereIsConsistent(t *testing.T) {
	c := newCluster(t)
	if report := Converge(context.Background(), c.env, []int64{404}); !report.Converged {
		t.Errorf("a trip absent everywhere is consistent: %v", report.Mismatches)
	}
}

func TestConvergeRowCountMismatch(t *testing.T) {
	c := newCluster(t)
	c.frag3.rowCount = 39
	text := joinedMismatches(Converge(context.Background(), c.env, nil))
	if !strings.Contains(text, "central=100 but frag2+frag3=99") {
		t.Errorf("got %s", text)
	}
}

func TestConvergeUnreachableNodeIsNeverAMatch(t *testing.T) {
	c := newCluster(t)
	c.put(5, 3, 2, 10.5, c.central, c.frag2)
	closed := httptest.NewServer(http.NotFoundHandler())
	c.env.Frag2URL = closed.URL
	closed.Close()
	report := Converge(context.Background(), c.env, []int64{5})
	text := joinedMismatches(report)
	if report.Converged || !strings.Contains(text, "frag2 is unreachable") ||
		!strings.Contains(text, "trip 5: frag2 is unreachable") {
		t.Errorf("got converged=%v:\n%s", report.Converged, text)
	}
	if strings.Contains(text, "row counts differ") {
		t.Error("counts cannot be compared while a node is unreachable")
	}
}

func TestConvergeNodeThatIsDownOrBrokenIsNeverAMatch(t *testing.T) {
	c := newCluster(t)
	c.put(5, 3, 2, 10.5, c.central, c.frag2)
	c.frag3.down = true
	c.frag2.statusCode = http.StatusInternalServerError
	report := Converge(context.Background(), c.env, []int64{5})
	text := joinedMismatches(report)
	if report.Converged || !strings.Contains(text, "frag3 is DOWN") ||
		!strings.Contains(text, "frag2 could not report its status") {
		t.Errorf("got converged=%v:\n%s", report.Converged, text)
	}
}

func TestConvergeUnknownRoleURL(t *testing.T) {
	c := newCluster(t)
	c.env.Frag3URL = ""
	report := Converge(context.Background(), c.env, []int64{5})
	if report.Converged || !strings.Contains(joinedMismatches(report), "no URL configured for frag3") {
		t.Errorf("got %v", report.Mismatches)
	}
}

func TestEnvURL(t *testing.T) {
	env := Env{CentralURL: "http://c", Frag2URL: "http://2"}
	if got, err := env.URL("frag2"); err != nil || got != "http://2" {
		t.Errorf("got %q, %v", got, err)
	}
	for _, role := range []string{"frag3", "mars", ""} {
		if _, err := env.URL(role); err == nil {
			t.Errorf("role %q should fail", role)
		}
	}
}

func TestDiffTripsOfIdenticalTrips(t *testing.T) {
	a := sampleTrip(1, 1, 1, 1)
	if diffs := diffTrips(a, a); len(diffs) != 0 {
		t.Errorf("got %v", diffs)
	}
}
