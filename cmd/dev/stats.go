package main

import (
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"stadvdb-mco2/internal/envfile"
	"stadvdb-mco2/internal/fragment"
	"stadvdb-mco2/internal/sample"
)

const (
	defaultCsvPath = "data/sample.csv"
	connectTimeout = 5 * time.Second
	queryTimeout   = 2 * time.Minute
	monthQuery     = "SELECT pickup_month, COUNT(*) FROM trips GROUP BY pickup_month"
	taxiTypeQuery  = "SELECT taxi_type, COUNT(*) FROM trips GROUP BY taxi_type"
	idQuery        = "SELECT trip_id FROM trips"
	centralName    = "central"
)

type nodeSpec struct {
	name   string
	dsnKey string
}

type rowSource interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}

var nodeSpecs = []nodeSpec{
	{centralName, "CENTRAL_DSN"},
	{fragment.Frag2, "FRAG2_DSN"},
	{fragment.Frag3, "FRAG3_DSN"},
}

func stats() bool {
	settings := envfile.Settings()
	csvOk := csvStats(envfile.Lookup(settings, "SAMPLE_CSV", defaultCsvPath))
	nodesOk := nodeStats(settings)
	return csvOk && nodesOk
}

func csvStats(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		fmt.Printf("  skip CSV stats: %s not found (see data/README.md)\n", path)
		return true
	}
	defer file.Close()
	months, err := countByMonth(file)
	if err != nil {
		fmt.Printf("  FAILED reading %s: %v\n", path, err)
		return false
	}
	halves, err := countByHalf(months)
	if err != nil {
		fmt.Printf("  FAILED splitting %s: %v\n", path, err)
		return false
	}
	printCounts(path, "pickup month", months)
	printHalves(halves)
	return true
}

func countByMonth(source io.Reader) (map[int]int, error) {
	if source == nil {
		return nil, errors.New("source is required")
	}
	reader := csv.NewReader(source)
	header, err := reader.Read()
	if err != nil {
		return nil, err
	}
	if err := sample.CheckHeader(header); err != nil {
		return nil, err
	}
	counts := map[int]int{}
	for {
		record, err := reader.Read()
		if err == io.EOF {
			return counts, nil
		}
		if err != nil {
			return nil, err
		}
		month, err := monthOfRecord(record)
		if err != nil {
			return nil, err
		}
		counts[month]++
	}
}

func monthOfRecord(record []string) (int, error) {
	if len(record) != len(sample.Header) {
		return 0, fmt.Errorf("want %d columns, got %d", len(sample.Header), len(record))
	}
	return sample.PickupMonth(record[sample.PickupColumn])
}

func countByHalf(months map[int]int) (map[string]int, error) {
	halves := map[string]int{}
	for month, count := range months {
		owner, err := fragment.Owner(fragment.Row{PickupMonth: month})
		if err != nil {
			return nil, err
		}
		halves[owner] += count
	}
	return halves, nil
}

func sortedKeys(counts ...map[int]int) []int {
	seen := map[int]bool{}
	for _, one := range counts {
		for month := range one {
			seen[month] = true
		}
	}
	months := make([]int, 0, len(seen))
	for month := range seen {
		months = append(months, month)
	}
	sort.Ints(months)
	return months
}

func printCounts(title, label string, counts map[int]int) {
	total := 0
	fmt.Printf("  %s rows by %s\n", title, label)
	for _, key := range sortedKeys(counts) {
		fmt.Printf("    %02d  %d\n", key, counts[key])
		total += counts[key]
	}
	fmt.Printf("    total     %d\n", total)
}

func printHalves(halves map[string]int) {
	fmt.Println("  rows per fragment owner")
	for _, name := range []string{fragment.Frag2, fragment.Frag3} {
		fmt.Printf("    %-8s %d\n", name, halves[name])
	}
}

func nodeStats(settings []string) bool {
	conns, err := openNodes(settings)
	if err != nil {
		fmt.Printf("  FAILED node stats, start the nodes first:\n%v\n", err)
		return false
	}
	defer closeAll(conns)
	months, monthsOk := collectCounts(conns, monthQuery, "pickup month")
	taxiTypes, taxiTypesOk := collectCounts(conns, taxiTypeQuery, "taxi_type")
	if !monthsOk || !taxiTypesOk {
		return false
	}
	monthUnionOk := reportUnion("pickup month", months)
	taxiUnionOk := reportUnion("taxi_type", taxiTypes)
	overlapOk := reportOverlap(conns)
	return monthUnionOk && taxiUnionOk && overlapOk
}

func collectCounts(conns map[string]*sql.DB, query, label string) (map[string]map[int]int, bool) {
	all := map[string]map[int]int{}
	for _, spec := range nodeSpecs {
		counts, err := queryCounts(conns[spec.name], query)
		if err != nil {
			fmt.Printf("  FAILED %s %s counts: %v\n", spec.name, label, err)
			return nil, false
		}
		all[spec.name] = counts
		printCounts(spec.name, label, counts)
	}
	return all, true
}

func openNodes(settings []string) (map[string]*sql.DB, error) {
	conns := map[string]*sql.DB{}
	var failures []error
	for _, spec := range nodeSpecs {
		conn, err := openNode(envfile.Lookup(settings, spec.dsnKey, ""))
		if err != nil {
			failures = append(failures, fmt.Errorf("  node %s unreachable: %w", spec.name, err))
			continue
		}
		conns[spec.name] = conn
	}
	if len(failures) > 0 {
		closeAll(conns)
		return nil, errors.Join(failures...)
	}
	return conns, nil
}

func openNode(dsn string) (*sql.DB, error) {
	if dsn == "" {
		return nil, errors.New("DSN is not set")
	}
	conn, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()
	if err := conn.PingContext(ctx); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func closeAll(conns map[string]*sql.DB) {
	for _, conn := range conns {
		conn.Close()
	}
}

func queryCounts(conn *sql.DB, query string) (map[int]int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()
	rows, err := conn.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanCounts(rows)
}

func scanCounts(rows rowSource) (map[int]int, error) {
	counts := map[int]int{}
	for rows.Next() {
		var month, count int
		if err := rows.Scan(&month, &count); err != nil {
			return nil, err
		}
		counts[month] = count
	}
	return counts, rows.Err()
}

func queryIDs(conn *sql.DB) ([]int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()
	rows, err := conn.QueryContext(ctx, idQuery)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanIDs(rows)
}

func scanIDs(rows rowSource) ([]int64, error) {
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func unionMismatches(label string, central, first, second map[int]int) []string {
	var problems []string
	for _, month := range sortedKeys(central, first, second) {
		if central[month] != first[month]+second[month] {
			problems = append(problems, fmt.Sprintf(
				"%s %02d: central=%d but frag2+frag3=%d",
				label, month, central[month], first[month]+second[month]))
		}
	}
	return problems
}

func countShared(first, second []int64) int {
	seen := make(map[int64]bool, len(first))
	for _, id := range first {
		seen[id] = true
	}
	shared := 0
	for _, id := range second {
		if seen[id] {
			shared++
		}
	}
	return shared
}

func reportUnion(label string, counts map[string]map[int]int) bool {
	problems := unionMismatches(
		label, counts[centralName], counts[fragment.Frag2], counts[fragment.Frag3])
	if len(problems) == 0 {
		fmt.Printf("  ok   frag2 + frag3 equals central for every %s\n", label)
		return true
	}
	for _, problem := range problems {
		fmt.Printf("  FAILED %s\n", problem)
	}
	return false
}

func reportOverlap(conns map[string]*sql.DB) bool {
	first, err := queryIDs(conns[fragment.Frag2])
	if err != nil {
		fmt.Printf("  FAILED %s trip ids: %v\n", fragment.Frag2, err)
		return false
	}
	second, err := queryIDs(conns[fragment.Frag3])
	if err != nil {
		fmt.Printf("  FAILED %s trip ids: %v\n", fragment.Frag3, err)
		return false
	}
	shared := countShared(first, second)
	if shared > 0 {
		fmt.Printf("  FAILED %d trip_ids appear in both fragments\n", shared)
		return false
	}
	fmt.Println("  ok   no trip_id appears in both fragments")
	return true
}
