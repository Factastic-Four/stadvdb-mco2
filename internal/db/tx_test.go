package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"reflect"
	"testing"
)

type recorder struct {
	queries     []string
	queryArgs   [][]driver.NamedValue
	queryRows   [][]driver.Value
	queryErr    error
	events      []string
	beginErr    error
	commitErr   error
	rollbackErr error
}

type fakeConnector struct{ rec *recorder }

func (c fakeConnector) Connect(context.Context) (driver.Conn, error) {
	return &fakeConn{rec: c.rec}, nil
}

func (c fakeConnector) Driver() driver.Driver { return fakeDriver{} }

type fakeDriver struct{}

func (fakeDriver) Open(string) (driver.Conn, error) { return nil, errors.New("unused") }

type fakeConn struct{ rec *recorder }

func (c *fakeConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *fakeConn) Close() error                        { return nil }
func (c *fakeConn) Begin() (driver.Tx, error)           { return nil, errors.New("unused") }

func (c *fakeConn) BeginTx(_ context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if c.rec.beginErr != nil {
		return nil, c.rec.beginErr
	}
	c.rec.events = append(c.rec.events, fmt.Sprintf("begin:%d", opts.Isolation))
	return fakeTx{rec: c.rec}, nil
}

func (c *fakeConn) QueryContext(
	_ context.Context, query string, args []driver.NamedValue,
) (driver.Rows, error) {
	c.rec.queries = append(c.rec.queries, query)
	c.rec.queryArgs = append(c.rec.queryArgs, args)
	if c.rec.queryErr != nil {
		return nil, c.rec.queryErr
	}
	return &fakeRows{rows: c.rec.queryRows}, nil
}

type fakeRows struct {
	rows  [][]driver.Value
	index int
}

func (r *fakeRows) Columns() []string {
	return []string{"trip_id", "taxi_type", "pickup_datetime", "pu_location_id",
		"fare_amount", "pickup_month", "version", "updated_at"}
}

func (r *fakeRows) Close() error { return nil }

func (r *fakeRows) Next(dest []driver.Value) error {
	if r.index >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.index])
	r.index++
	return nil
}

type fakeTx struct{ rec *recorder }

func (t fakeTx) Commit() error {
	t.rec.events = append(t.rec.events, "commit")
	return t.rec.commitErr
}

func (t fakeTx) Rollback() error {
	t.rec.events = append(t.rec.events, "rollback")
	return t.rec.rollbackErr
}

func openFake(t *testing.T) (*sql.DB, *recorder) {
	t.Helper()
	rec := &recorder{}
	d := sql.OpenDB(fakeConnector{rec: rec})
	t.Cleanup(func() { d.Close() })
	return d, rec
}

func noop(*sql.Tx) error { return nil }

func TestParseIsolation(t *testing.T) {
	cases := map[string]sql.IsolationLevel{
		"READ UNCOMMITTED": sql.LevelReadUncommitted,
		"read committed":   sql.LevelReadCommitted,
		"Repeatable Read":  sql.LevelRepeatableRead,
		"serializable":     sql.LevelSerializable,
		"RU":               sql.LevelReadUncommitted,
		"rc":               sql.LevelReadCommitted,
		"RR":               sql.LevelRepeatableRead,
		"Ser":              sql.LevelSerializable,
		"  SER  ":          sql.LevelSerializable,
	}
	for input, want := range cases {
		got, err := ParseIsolation(input)
		if err != nil || got != want {
			t.Errorf("ParseIsolation(%q) = %v, %v; want %v", input, got, err, want)
		}
	}
}

func TestParseIsolationRejectsUnknown(t *testing.T) {
	for _, input := range []string{"", "snapshot", "READ  COMMITTED", "R", "SERIALIZABLE;"} {
		if _, err := ParseIsolation(input); err == nil {
			t.Errorf("ParseIsolation(%q) should fail", input)
		}
	}
}

func TestWithTxCommitsAtTheGivenLevel(t *testing.T) {
	d, rec := openFake(t)
	err := WithTx(context.Background(), d, sql.LevelSerializable, noop)
	want := []string{fmt.Sprintf("begin:%d", sql.LevelSerializable), "commit"}
	if err != nil || !reflect.DeepEqual(rec.events, want) {
		t.Errorf("got %v, %v; want %v", rec.events, err, want)
	}
}

func TestWithTxRollsBackAndReturnsTheOriginalError(t *testing.T) {
	d, rec := openFake(t)
	boom := errors.New("boom")
	err := WithTx(context.Background(), d, sql.LevelReadCommitted,
		func(*sql.Tx) error { return boom })
	if err != boom {
		t.Errorf("got %v, want the original error", err)
	}
	if got := rec.events[len(rec.events)-1]; got != "rollback" {
		t.Errorf("last event %q, want rollback", got)
	}
}

func TestWithTxWrapsBothErrorsWhenRollbackFails(t *testing.T) {
	d, rec := openFake(t)
	rec.rollbackErr = errors.New("rollback broke")
	boom := errors.New("boom")
	err := WithTx(context.Background(), d, sql.LevelReadCommitted,
		func(*sql.Tx) error { return boom })
	if !errors.Is(err, boom) || !errors.Is(err, rec.rollbackErr) {
		t.Errorf("error %v should wrap both the original and the rollback error", err)
	}
}

func TestWithTxWrapsCommitError(t *testing.T) {
	d, rec := openFake(t)
	rec.commitErr = errors.New("commit broke")
	err := WithTx(context.Background(), d, sql.LevelReadCommitted, noop)
	if !errors.Is(err, rec.commitErr) {
		t.Errorf("got %v, want it to wrap the commit error", err)
	}
}

func TestWithTxBeginErrorSkipsTheFunction(t *testing.T) {
	d, rec := openFake(t)
	rec.beginErr = errors.New("begin broke")
	called := false
	err := WithTx(context.Background(), d, sql.LevelReadCommitted,
		func(*sql.Tx) error { called = true; return nil })
	if !errors.Is(err, rec.beginErr) || called {
		t.Errorf("got %v, called=%v", err, called)
	}
}

func TestWithTxRollsBackOnPanicAndRepanics(t *testing.T) {
	d, rec := openFake(t)
	defer func() {
		if recovered := recover(); recovered != "kaboom" {
			t.Errorf("recovered %v, want the original panic value", recovered)
		}
		if got := rec.events[len(rec.events)-1]; got != "rollback" {
			t.Errorf("last event %q, want rollback", got)
		}
	}()
	_ = WithTx(context.Background(), d, sql.LevelReadCommitted,
		func(*sql.Tx) error { panic("kaboom") })
	t.Error("WithTx should have panicked")
}

func TestWithTxPanicWithFailedRollbackReportsBoth(t *testing.T) {
	d, rec := openFake(t)
	rec.rollbackErr = errors.New("rollback broke")
	defer func() {
		err, isError := recover().(error)
		if !isError || !errors.Is(err, rec.rollbackErr) {
			t.Errorf("panic value %v should wrap the rollback error", err)
		}
	}()
	_ = WithTx(context.Background(), d, sql.LevelReadCommitted,
		func(*sql.Tx) error { panic("kaboom") })
}

func TestWithTxRejectsNilArguments(t *testing.T) {
	d, _ := openFake(t)
	if err := WithTx(context.Background(), nil, sql.LevelReadCommitted, noop); err == nil {
		t.Error("nil database should fail")
	}
	if err := WithTx(context.Background(), d, sql.LevelReadCommitted, nil); err == nil {
		t.Error("nil function should fail")
	}
}

func TestIsolationNamesAreOrderedAndParseable(t *testing.T) {
	names := IsolationNames()
	if len(names) != 4 || names[0] != "READ UNCOMMITTED" || names[3] != "SERIALIZABLE" {
		t.Fatalf("got %v", names)
	}
	for _, name := range names {
		if _, err := ParseIsolation(name); err != nil {
			t.Errorf("%s does not parse: %v", name, err)
		}
	}
}

func TestIsolationNameRoundTrips(t *testing.T) {
	for _, name := range []string{
		"READ UNCOMMITTED", "READ COMMITTED", "REPEATABLE READ", "SERIALIZABLE",
	} {
		level, err := ParseIsolation(name)
		if err != nil || IsolationName(level) != name {
			t.Errorf("%s: got level %v, name %q, err %v", name, level, IsolationName(level), err)
		}
	}
	if IsolationName(sql.LevelDefault) != "DEFAULT" {
		t.Error("the default level should be named DEFAULT")
	}
}
