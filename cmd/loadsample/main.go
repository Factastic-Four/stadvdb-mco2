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
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"time"

	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/fragment"
)

const (
	columnCount = 11
	batchSize   = 1000
	timeLayout  = "2006-01-02 15:04:05"
)

var header = []string{"trip_id", "taxi_type", "pickup_datetime", "dropoff_datetime", "pu_location_id",
	"do_location_id", "passenger_count", "trip_distance", "fare_amount", "tip_amount", "total_amount"}

func main() {
	csvPath := flag.String("csv", getenv("SAMPLE_CSV", "data/sample.csv"), "path to the sample CSV")
	centralDSN := flag.String("central-dsn", os.Getenv("CENTRAL_DSN"), "DSN of the central MySQL")
	frag2DSN := flag.String("frag2-dsn", os.Getenv("FRAG2_DSN"), "DSN of the frag2 MySQL")
	frag3DSN := flag.String("frag3-dsn", os.Getenv("FRAG3_DSN"), "DSN of the frag3 MySQL")
	flag.Parse()

	ctx := context.Background()
	targets := map[string]*sql.DB{}
	for name, dsn := range map[string]string{"central": *centralDSN, fragment.Frag2: *frag2DSN, fragment.Frag3: *frag3DSN} {
		if dsn == "" {
			log.Fatalf("missing DSN for %s (flag or env)", name)
		}
		d, err := db.Open(ctx, dsn)
		if err != nil {
			log.Fatalf("%s: %v", name, err)
		}
		defer d.Close()
		targets[name] = d
	}

	f, err := os.Open(*csvPath)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	r := csv.NewReader(f)
	got, err := r.Read()
	if err != nil {
		log.Fatal(err)
	}
	if strings.Join(got, ",") != strings.Join(header, ",") {
		log.Fatalf("unexpected CSV header %v, want %v", got, header)
	}

	batches := map[string][][]any{}
	counts := map[string]int{}
	flush := func(node string) {
		if len(batches[node]) == 0 {
			return
		}
		if err := insertBatch(ctx, targets[node], batches[node]); err != nil {
			log.Fatalf("insert into %s: %v", node, err)
		}
		counts[node] += len(batches[node])
		batches[node] = nil
	}
	add := func(node string, row []any) {
		batches[node] = append(batches[node], row)
		if len(batches[node]) >= batchSize {
			flush(node)
		}
	}

	for line := 2; ; line++ {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			log.Fatalf("line %d: %v", line, err)
		}
		row, month, err := parseRow(rec)
		if err != nil {
			log.Fatalf("line %d: %v", line, err)
		}
		owner, err := fragment.Owner(fragment.Row{PickupMonth: month})
		if err != nil {
			log.Fatalf("line %d: %v", line, err)
		}
		add("central", row)
		add(owner, row)
	}
	for node := range targets {
		flush(node)
	}
	fmt.Printf("loaded: central=%d frag2=%d frag3=%d\n", counts["central"], counts[fragment.Frag2], counts[fragment.Frag3])
}

// parseRow converts a CSV record to the 12 insert values (11 columns + pickup_month).
func parseRow(rec []string) (row []any, month int, err error) {
	if len(rec) != columnCount {
		return nil, 0, fmt.Errorf("want %d columns, got %d", columnCount, len(rec))
	}
	pickup, err := time.Parse(timeLayout, rec[2])
	if err != nil {
		return nil, 0, fmt.Errorf("pickup_datetime: %w", err)
	}
	row = make([]any, 0, columnCount+1)
	for _, v := range rec {
		if v == "" {
			row = append(row, nil) // NULL; NOT NULL columns will be rejected by MySQL
		} else {
			row = append(row, v)
		}
	}
	return append(row, int(pickup.Month())), int(pickup.Month()), nil
}

func insertBatch(ctx context.Context, d *sql.DB, rows [][]any) error {
	const cols = columnCount + 1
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

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
