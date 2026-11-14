// Command loadsample is a ONE-TIME bootstrap: it reads a CSV sample, inserts every
// row into the central node and each row into its owning fragment node, using
// direct database connections (no outbox, no HTTP).
//
// Expected CSV header (exact names, in this order):
//
//	trip_id,taxi_type,pickup_datetime,dropoff_datetime,pu_location_id,do_location_id,
//	passenger_count,trip_distance,fare_amount,tip_amount,total_amount
//
// Datetimes are "YYYY-MM-DD HH:MM:SS". passenger_count and the distance/money
// columns may be empty (stored as NULL); all others are required. pickup_month
// is derived from pickup_datetime.
package main

import (
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/fragment"
	"stadvdb-mco2/internal/sample"
)

const batchSize = 1000

var header = sample.Header

var nodeNames = []string{config.RoleCentral, fragment.Frag2, fragment.Frag3}

type options struct {
	csvPath string
	node    string
	dsns    map[string]string
}

func validateNode(node string) error {
	if node == "" {
		return nil
	}
	for _, known := range nodeNames {
		if node == known {
			return nil
		}
	}
	return fmt.Errorf("-node must be central, frag2 or frag3, got %q", node)
}

func parseOptions(args []string, getenv func(string) string, output io.Writer) (options, error) {
	flags := flag.NewFlagSet("loadsample", flag.ContinueOnError)
	flags.SetOutput(output)
	csvPath := flags.String("csv", envOr(getenv, "SAMPLE_CSV", "data/sample.csv"),
		"path to the sample CSV")
	node := flags.String("node", "", "load only this node's rows: central, frag2 or frag3")
	nodeDSN := flags.String("dsn", getenv("DATABASE_DSN"), "DSN of the local MySQL, used with -node")
	centralDSN := flags.String("central-dsn", getenv("CENTRAL_DSN"), "DSN of the central MySQL")
	frag2DSN := flags.String("frag2-dsn", getenv("FRAG2_DSN"), "DSN of the frag2 MySQL")
	frag3DSN := flags.String("frag3-dsn", getenv("FRAG3_DSN"), "DSN of the frag3 MySQL")
	if err := flags.Parse(args); err != nil {
		return options{}, err
	}
	if err := validateNode(*node); err != nil {
		return options{}, err
	}
	opts := options{csvPath: *csvPath, node: *node}
	if *node != "" {
		opts.dsns = map[string]string{*node: *nodeDSN}
		return opts, requireDSNs(opts.dsns, "set DATABASE_DSN in the node's env file or pass -dsn")
	}
	opts.dsns = map[string]string{
		config.RoleCentral: *centralDSN, fragment.Frag2: *frag2DSN, fragment.Frag3: *frag3DSN,
	}
	return opts, requireDSNs(opts.dsns, "set CENTRAL_DSN, FRAG2_DSN and FRAG3_DSN or pass the flags")
}

func requireDSNs(dsns map[string]string, hint string) error {
	for _, name := range nodeNames {
		if dsn, wanted := dsns[name]; wanted && dsn == "" {
			return fmt.Errorf("missing DSN for %s: %s", name, hint)
		}
	}
	return nil
}

func envOr(getenv func(string) string, key, fallback string) string {
	if value := getenv(key); value != "" {
		return value
	}
	return fallback
}

func targetsFor(node, owner string) []string {
	switch {
	case node == "":
		return []string{config.RoleCentral, owner}
	case node == config.RoleCentral:
		return []string{config.RoleCentral}
	case node == owner:
		return []string{node}
	}
	return nil
}

func readHeader(reader *csv.Reader) error {
	got, err := reader.Read()
	if err != nil {
		return err
	}
	return sample.CheckHeader(got)
}

func processRecords(
	reader *csv.Reader, node string, add func(target string, row []any) error,
) error {
	for line := 2; ; line++ {
		rec, err := reader.Read()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("line %d: %w", line, err)
		}
		if err := routeRecord(rec, node, add); err != nil {
			return fmt.Errorf("line %d: %w", line, err)
		}
	}
}

func routeRecord(rec []string, node string, add func(target string, row []any) error) error {
	row, month, err := parseRow(rec)
	if err != nil {
		return err
	}
	owner, err := fragment.Owner(fragment.Row{PickupMonth: month})
	if err != nil {
		return err
	}
	for _, target := range targetsFor(node, owner) {
		if err := add(target, row); err != nil {
			return err
		}
	}
	return nil
}

type loader struct {
	ctx     context.Context
	targets map[string]*sql.DB
	batches map[string][][]any
	counts  map[string]int
}

func newLoader(ctx context.Context, targets map[string]*sql.DB) *loader {
	return &loader{
		ctx: ctx, targets: targets, batches: map[string][][]any{}, counts: map[string]int{},
	}
}

func (l *loader) add(target string, row []any) error {
	l.batches[target] = append(l.batches[target], row)
	if len(l.batches[target]) >= batchSize {
		return l.flush(target)
	}
	return nil
}

func (l *loader) flush(target string) error {
	if len(l.batches[target]) == 0 {
		return nil
	}
	if err := insertBatch(l.ctx, l.targets[target], l.batches[target]); err != nil {
		return fmt.Errorf("insert into %s: %w", target, err)
	}
	l.counts[target] += len(l.batches[target])
	l.batches[target] = nil
	return nil
}

func (l *loader) flushAll() error {
	for target := range l.targets {
		if err := l.flush(target); err != nil {
			return err
		}
	}
	return nil
}

func openTargets(ctx context.Context, dsns map[string]string) (map[string]*sql.DB, error) {
	targets := map[string]*sql.DB{}
	for name, dsn := range dsns {
		d, err := db.Open(ctx, dsn)
		if err != nil {
			closeTargets(targets)
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		targets[name] = d
	}
	return targets, nil
}

func closeTargets(targets map[string]*sql.DB) {
	for _, d := range targets {
		d.Close()
	}
}

func summary(node string, counts map[string]int) string {
	if node != "" {
		return fmt.Sprintf("loaded into %s: %d rows", node, counts[node])
	}
	return fmt.Sprintf("loaded: central=%d frag2=%d frag3=%d",
		counts[config.RoleCentral], counts[fragment.Frag2], counts[fragment.Frag3])
}

func run(args []string, out io.Writer) error {
	opts, err := parseOptions(args, os.Getenv, out)
	if err != nil {
		return err
	}
	ctx := context.Background()
	targets, err := openTargets(ctx, opts.dsns)
	if err != nil {
		return err
	}
	defer closeTargets(targets)
	file, err := os.Open(opts.csvPath)
	if err != nil {
		return err
	}
	defer file.Close()
	reader := csv.NewReader(file)
	if err := readHeader(reader); err != nil {
		return err
	}
	load := newLoader(ctx, targets)
	if err := processRecords(reader, opts.node, load.add); err != nil {
		return err
	}
	if err := load.flushAll(); err != nil {
		return err
	}
	fmt.Fprintln(out, summary(opts.node, load.counts))
	return nil
}

func main() {
	err := run(os.Args[1:], os.Stdout)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		log.Fatal(err)
	}
}

// parseRow converts a CSV record to the 12 insert values (11 columns + pickup_month).
func parseRow(rec []string) (row []any, month int, err error) {
	if len(rec) != len(header) {
		return nil, 0, fmt.Errorf("want %d columns, got %d", len(header), len(rec))
	}
	month, err = sample.PickupMonth(rec[sample.PickupColumn])
	if err != nil {
		return nil, 0, err
	}
	row = make([]any, 0, len(header)+1)
	for _, v := range rec {
		if v == "" {
			row = append(row, nil) // NULL; NOT NULL columns will be rejected by MySQL
		} else {
			row = append(row, v)
		}
	}
	return append(row, month), month, nil
}

func insertBatch(ctx context.Context, d *sql.DB, rows [][]any) error {
	cols := len(header) + 1
	placeholders := "(" + strings.TrimSuffix(strings.Repeat("?,", cols), ",") + ")"
	var sb strings.Builder
	sb.WriteString(`INSERT INTO trips (` + strings.Join(header, ",") + `,pickup_month) VALUES `)
	args := make([]any, 0, len(rows)*cols)
	for i, row := range rows {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(placeholders)
		args = append(args, row...)
	}
	sb.WriteString(` ON DUPLICATE KEY UPDATE trip_id = trip_id`) // re-running the loader is harmless
	_, err := d.ExecContext(ctx, sb.String(), args...)
	return err
}
