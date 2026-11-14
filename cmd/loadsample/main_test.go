package main

import (
	"bytes"
	"encoding/csv"
	"errors"
	"strings"
	"testing"
)

func TestParseRowAddsPickupMonth(t *testing.T) {
	row, month, err := parseRow([]string{"1", "2", "2025-09-03 10:11:12", "161", "12.50"})
	if err != nil || month != 9 {
		t.Fatalf("got month %d, %v; want 9", month, err)
	}
	if len(row) != 6 || row[5] != 9 || row[4] != "12.50" {
		t.Errorf("unexpected row %v", row)
	}
}

func TestParseRowTurnsEmptyIntoNull(t *testing.T) {
	row, _, err := parseRow([]string{"1", "1", "2025-01-03 10:11:12", "", "12.50"})
	if err != nil || row[3] != nil {
		t.Errorf("got %v, %v; want nil for the empty column", row, err)
	}
}

func TestParseRowRejectsBadInput(t *testing.T) {
	bad := map[string][]string{
		"too few columns": {"1", "1", "2025-01-03 10:11:12"},
		"bad datetime":    {"1", "1", "yesterday", "161", "12.50"},
	}
	for name, record := range bad {
		if _, _, err := parseRow(record); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

const csvHead = "trip_id,taxi_type,pickup_datetime,pu_location_id,fare_amount\n"

func parse(t *testing.T, content string) *csv.Reader {
	t.Helper()
	reader := csv.NewReader(strings.NewReader(content))
	if err := readHeader(reader); err != nil {
		t.Fatal(err)
	}
	return reader
}

type collected map[string][]string

func (c collected) add(target string, row []any) error {
	c[target] = append(c[target], row[0].(string))
	return nil
}

const twoHalves = csvHead +
	"1,1,2025-02-03 10:00:00,100,5.00\n" +
	"2,2,2025-09-03 10:00:00,101,6.00\n" +
	"3,1,2025-06-30 23:59:59,102,7.00\n"

func TestWithoutNodeEveryRowGoesToCentralAndItsOwner(t *testing.T) {
	got := collected{}
	if err := processRecords(parse(t, twoHalves), "", got.add); err != nil {
		t.Fatal(err)
	}
	if len(got["central"]) != 3 || strings.Join(got["frag2"], ",") != "1,3" ||
		strings.Join(got["frag3"], ",") != "2" {
		t.Errorf("got %v", got)
	}
}

func TestNodeModeLoadsOnlyThatNodesRows(t *testing.T) {
	cases := map[string]map[string]string{
		"frag2":   {"frag2": "1,3"},
		"frag3":   {"frag3": "2"},
		"central": {"central": "1,2,3"},
	}
	for node, want := range cases {
		got := collected{}
		if err := processRecords(parse(t, twoHalves), node, got.add); err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) || strings.Join(got[node], ",") != want[node] {
			t.Errorf("-node %s: got %v, want %v", node, got, want)
		}
	}
}

func TestProcessRecordsReportsTheBadLine(t *testing.T) {
	content := csvHead + "1,1,2025-02-03 10:00:00,100,5.00\n2,1,yesterday,100,5.00\n"
	err := processRecords(parse(t, content), "", collected{}.add)
	if err == nil || !strings.Contains(err.Error(), "line 3") {
		t.Errorf("got %v, want an error naming line 3", err)
	}
	failing := func(string, []any) error { return errors.New("insert failed") }
	err = processRecords(parse(t, twoHalves), "frag2", failing)
	if err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("an add failure should name its line: %v", err)
	}
}

func TestReadHeaderRejectsAWrongHeader(t *testing.T) {
	reader := csv.NewReader(strings.NewReader("a,b,c\n1,2,3\n"))
	if err := readHeader(reader); err == nil {
		t.Error("a wrong header should be rejected")
	}
	if err := readHeader(csv.NewReader(strings.NewReader(""))); err == nil {
		t.Error("an empty file should be rejected")
	}
}

func TestTargetsFor(t *testing.T) {
	cases := []struct {
		node, owner string
		want        string
	}{
		{"", "frag2", "central,frag2"},
		{"", "frag3", "central,frag3"},
		{"central", "frag2", "central"},
		{"frag2", "frag2", "frag2"},
		{"frag2", "frag3", ""},
		{"frag3", "frag3", "frag3"},
	}
	for _, c := range cases {
		if got := strings.Join(targetsFor(c.node, c.owner), ","); got != c.want {
			t.Errorf("targetsFor(%q, %q) = %q, want %q", c.node, c.owner, got, c.want)
		}
	}
}

func TestValidateNode(t *testing.T) {
	for _, good := range []string{"", "central", "frag2", "frag3"} {
		if err := validateNode(good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
	for _, bad := range []string{"frag4", "Central", "all", " frag2"} {
		if err := validateNode(bad); err == nil || !strings.Contains(err.Error(), "-node") {
			t.Errorf("%q should be rejected with a clear message, got %v", bad, err)
		}
	}
}

func envOf(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestParseOptionsNodeModeUsesTheLocalDSN(t *testing.T) {
	getenv := envOf(map[string]string{"DATABASE_DSN": "local-dsn", "SAMPLE_CSV": "/data/s.csv"})
	opts, err := parseOptions([]string{"-node", "frag2"}, getenv, &bytes.Buffer{})
	if err != nil || opts.node != "frag2" || opts.csvPath != "/data/s.csv" ||
		len(opts.dsns) != 1 || opts.dsns["frag2"] != "local-dsn" {
		t.Errorf("got %+v, %v", opts, err)
	}
	opts, err = parseOptions([]string{"-node", "frag3", "-dsn", "flag-dsn"}, getenv, &bytes.Buffer{})
	if err != nil || opts.dsns["frag3"] != "flag-dsn" {
		t.Errorf("-dsn should beat the env: %+v, %v", opts, err)
	}
}

func TestParseOptionsNodeModeNeedsALocalDSN(t *testing.T) {
	_, err := parseOptions([]string{"-node", "frag2"}, envOf(nil), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "DATABASE_DSN") {
		t.Errorf("got %v", err)
	}
}

func TestParseOptionsRejectsABadNodeBeforeAnythingElse(t *testing.T) {
	getenv := envOf(map[string]string{"DATABASE_DSN": "x"})
	if _, err := parseOptions([]string{"-node", "mars"}, getenv, &bytes.Buffer{}); err == nil {
		t.Error("an unknown node should be rejected")
	}
}

func TestParseOptionsWithoutNodeBehavesAsBefore(t *testing.T) {
	getenv := envOf(map[string]string{"CENTRAL_DSN": "c", "FRAG2_DSN": "2", "FRAG3_DSN": "3"})
	opts, err := parseOptions(nil, getenv, &bytes.Buffer{})
	if err != nil || opts.node != "" || len(opts.dsns) != 3 || opts.csvPath != "data/sample.csv" ||
		opts.dsns["central"] != "c" || opts.dsns["frag3"] != "3" {
		t.Errorf("got %+v, %v", opts, err)
	}
	partial := envOf(map[string]string{"CENTRAL_DSN": "c", "FRAG2_DSN": "2"})
	if _, err := parseOptions(nil, partial, &bytes.Buffer{}); err == nil ||
		!strings.Contains(err.Error(), "frag3") {
		t.Errorf("a missing DSN should be named: %v", err)
	}
}

func TestSummary(t *testing.T) {
	counts := map[string]int{"central": 10, "frag2": 6, "frag3": 4}
	if got := summary("", counts); got != "loaded: central=10 frag2=6 frag3=4" {
		t.Errorf("got %q", got)
	}
	if got := summary("frag2", counts); got != "loaded into frag2: 6 rows" {
		t.Errorf("got %q", got)
	}
}

func TestRunRejectsABadNodeAndAMissingDSN(t *testing.T) {
	if err := run([]string{"-node", "nope"}, &bytes.Buffer{}); err == nil {
		t.Error("a bad node should fail")
	}
	t.Setenv("DATABASE_DSN", "")
	if err := run([]string{"-node", "frag2"}, &bytes.Buffer{}); err == nil {
		t.Error("a missing DSN should fail")
	}
}
