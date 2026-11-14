package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"stadvdb-mco2/internal/fragment"
)

const csvHeader = "trip_id,taxi_type,pickup_datetime,pu_location_id,fare_amount\n"

func csvRow(id, pickup string) string {
	return id + ",1," + pickup + ",161,5.00\n"
}

func TestCountByMonth(t *testing.T) {
	content := csvHeader +
		csvRow("1", "2025-01-05 10:00:00") +
		csvRow("2", "2025-01-20 10:00:00") +
		csvRow("3", "2025-07-01 00:00:00")
	got, err := countByMonth(strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[int]int{1: 2, 7: 1}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestCountByMonthRejectsBadInput(t *testing.T) {
	bad := map[string]string{
		"empty":        "",
		"wrong header": "a,b,c\n",
		"short row":    csvHeader + "1,1,2025-01-05 10:00:00\n",
		"bad date":     csvHeader + csvRow("1", "not a date"),
	}
	for name, content := range bad {
		if _, err := countByMonth(strings.NewReader(content)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if _, err := countByMonth(nil); err == nil {
		t.Error("nil source: expected an error")
	}
}

func TestCountByHalf(t *testing.T) {
	months := map[int]int{1: 2, 6: 3, 7: 4, 12: 5}
	got, err := countByHalf(months)
	if err != nil {
		t.Fatal(err)
	}
	if got[fragment.Frag2] != 5 || got[fragment.Frag3] != 9 {
		t.Errorf("got %v, want frag2=5 frag3=9", got)
	}
}

func TestCountByHalfRejectsBadMonth(t *testing.T) {
	if _, err := countByHalf(map[int]int{13: 1}); err == nil {
		t.Error("month 13 should fail")
	}
}

func TestSortedMonthsMergesAndSorts(t *testing.T) {
	got := sortedKeys(map[int]int{7: 1, 1: 1}, map[int]int{3: 1, 7: 1})
	if want := []int{1, 3, 7}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestUnionMismatches(t *testing.T) {
	central := map[int]int{1: 5, 7: 4}
	if got := unionMismatches("month", central, map[int]int{1: 5}, map[int]int{7: 4}); len(got) != 0 {
		t.Errorf("matching data reported problems: %v", got)
	}
	got := unionMismatches("month", central, map[int]int{1: 4}, map[int]int{7: 4})
	if len(got) != 1 || !strings.Contains(got[0], "month 01") {
		t.Errorf("want one problem for month 01, got %v", got)
	}
}

func TestCountShared(t *testing.T) {
	if got := countShared([]int64{1, 2, 3}, []int64{4, 5}); got != 0 {
		t.Errorf("disjoint ids: got %d, want 0", got)
	}
	if got := countShared([]int64{1, 2, 3}, []int64{3, 2, 9}); got != 2 {
		t.Errorf("overlapping ids: got %d, want 2", got)
	}
}

type fakeRows struct {
	values  [][]int64
	index   int
	scanErr error
	rowsErr error
}

func (f *fakeRows) Next() bool {
	f.index++
	return f.index <= len(f.values)
}

func (f *fakeRows) Scan(dest ...any) error {
	if f.scanErr != nil {
		return f.scanErr
	}
	for position, target := range dest {
		switch typed := target.(type) {
		case *int:
			*typed = int(f.values[f.index-1][position])
		case *int64:
			*typed = f.values[f.index-1][position]
		}
	}
	return nil
}

func (f *fakeRows) Err() error { return f.rowsErr }

func TestScanMonthCounts(t *testing.T) {
	got, err := scanCounts(&fakeRows{values: [][]int64{{1, 10}, {7, 20}}})
	if err != nil || !reflect.DeepEqual(got, map[int]int{1: 10, 7: 20}) {
		t.Errorf("got %v, %v", got, err)
	}
	broken := &fakeRows{scanErr: errors.New("boom"), values: [][]int64{{1, 1}}}
	if _, err := scanCounts(broken); err == nil {
		t.Error("scan error should be returned")
	}
}

func TestScanIDs(t *testing.T) {
	got, err := scanIDs(&fakeRows{values: [][]int64{{4}, {9}}})
	if err != nil || !reflect.DeepEqual(got, []int64{4, 9}) {
		t.Errorf("got %v, %v", got, err)
	}
	if _, err := scanIDs(&fakeRows{rowsErr: errors.New("boom")}); err == nil {
		t.Error("rows error should be returned")
	}
}

func closedMySQLDSN(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.NotFoundHandler())
	address := server.Listener.Addr().String()
	server.Close()
	return "root:pw@tcp(" + address + ")/mco2"
}

func TestOpenNodesNamesEveryUnreachableNode(t *testing.T) {
	dsn := closedMySQLDSN(t)
	settings := []string{"CENTRAL_DSN=" + dsn, "FRAG2_DSN=" + dsn, "FRAG3_DSN="}
	conns, err := openNodes(settings)
	if err == nil || conns != nil {
		t.Fatalf("got %v, %v; want an error and no connections", conns, err)
	}
	for _, name := range []string{"central", "frag2", "frag3"} {
		if !strings.Contains(err.Error(), "node "+name+" unreachable") {
			t.Errorf("the error does not name %s: %v", name, err)
		}
	}
}

func TestStatsExitsNonZeroWhenANodeIsUnreachable(t *testing.T) {
	dsn := closedMySQLDSN(t)
	t.Setenv("CENTRAL_DSN", dsn)
	t.Setenv("FRAG2_DSN", dsn)
	t.Setenv("FRAG3_DSN", dsn)
	t.Setenv("SAMPLE_CSV", "no-such-sample.csv")
	if code := run([]string{"stats"}); code != 1 {
		t.Errorf("exit code %d, want 1", code)
	}
}

func TestRunUsageAndUnknownCommand(t *testing.T) {
	if code := run(nil); code != 2 {
		t.Errorf("no arguments: exit code %d, want 2", code)
	}
	if code := run([]string{"explode"}); code != 2 {
		t.Errorf("unknown command: exit code %d, want 2", code)
	}
	if code := run([]string{"stats", "extra"}); code != 2 {
		t.Errorf("too many arguments: exit code %d, want 2", code)
	}
}
