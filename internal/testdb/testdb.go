package testdb

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/migrations"
)

const (
	adminDSNEnv     = "TEST_ADMIN_DSN"
	defaultAdminDSN = "root:mco2pass@tcp(127.0.0.1:3307)/?parseTime=true"
	setupTimeout    = 5 * time.Second
)

func Open(t *testing.T, schema string) *sql.DB {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	dsn := adminDSN()
	createSchema(ctx, t, dsn, schema)
	d, err := db.Open(ctx, strings.Replace(dsn, ")/", ")/"+schema, 1))
	failOn(t, err)
	t.Cleanup(func() { d.Close() })
	failOn(t, db.Migrate(ctx, d, migrations.Files))
	return d
}

func SeedTrip(t *testing.T, d *sql.DB, id int64) {
	t.Helper()
	_, err := d.Exec(`REPLACE INTO trips (trip_id, taxi_type, pickup_datetime, pu_location_id,
		fare_amount, pickup_month) VALUES (?, 1, '2025-03-04 08:30:00', 161, 10.00, 3)`, id)
	failOn(t, err)
	t.Cleanup(func() { d.Exec(`DELETE FROM trips WHERE trip_id = ?`, id) })
}

func adminDSN() string {
	if dsn := os.Getenv(adminDSNEnv); dsn != "" {
		return dsn
	}
	return defaultAdminDSN
}

func createSchema(ctx context.Context, t *testing.T, dsn, schema string) {
	t.Helper()
	admin, err := sql.Open("mysql", dsn)
	if err == nil {
		defer admin.Close()
		err = admin.PingContext(ctx)
	}
	if err != nil {
		t.Skipf("dev MySQL is not reachable (start it with `make up`): %v", err)
	}
	_, err = admin.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS "+schema)
	failOn(t, err)
}

func failOn(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
