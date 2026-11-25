package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

var isolationLevels = map[string]sql.IsolationLevel{
	"READ UNCOMMITTED": sql.LevelReadUncommitted,
	"RU":               sql.LevelReadUncommitted,
	"READ COMMITTED":   sql.LevelReadCommitted,
	"RC":               sql.LevelReadCommitted,
	"REPEATABLE READ":  sql.LevelRepeatableRead,
	"RR":               sql.LevelRepeatableRead,
	"SERIALIZABLE":     sql.LevelSerializable,
	"SER":              sql.LevelSerializable,
}

func ParseIsolation(name string) (sql.IsolationLevel, error) {
	level, found := isolationLevels[strings.ToUpper(strings.TrimSpace(name))]
	if !found {
		return sql.LevelDefault, fmt.Errorf(
			"unknown isolation level %q: use READ UNCOMMITTED, READ COMMITTED, "+
				"REPEATABLE READ, SERIALIZABLE, or RU, RC, RR, SER", name)
	}
	return level, nil
}

func IsolationNames() []string {
	levels := []sql.IsolationLevel{
		sql.LevelReadUncommitted, sql.LevelReadCommitted,
		sql.LevelRepeatableRead, sql.LevelSerializable,
	}
	names := make([]string, 0, len(levels))
	for _, level := range levels {
		names = append(names, IsolationName(level))
	}
	return names
}

func IsolationName(level sql.IsolationLevel) string {
	names := map[sql.IsolationLevel]string{
		sql.LevelReadUncommitted: "READ UNCOMMITTED",
		sql.LevelReadCommitted:   "READ COMMITTED",
		sql.LevelRepeatableRead:  "REPEATABLE READ",
		sql.LevelSerializable:    "SERIALIZABLE",
	}
	if name, found := names[level]; found {
		return name
	}
	return "DEFAULT"
}

// ErrRollback marks an error whose transaction could not be rolled back.
var ErrRollback = errors.New("rollback")

func WithTx(
	ctx context.Context, d *sql.DB, level sql.IsolationLevel, fn func(tx *sql.Tx) error,
) error {
	if d == nil || fn == nil {
		return errors.New("WithTx needs a database and a function")
	}
	tx, err := d.BeginTx(ctx, &sql.TxOptions{Isolation: level})
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer rollbackOnPanic(tx)
	if err := fn(tx); err != nil {
		return rollbackAfter(tx, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func rollbackAfter(tx *sql.Tx, original error) error {
	rollbackErr := tx.Rollback()
	if rollbackErr == nil {
		return original
	}
	return errors.Join(original, fmt.Errorf("%w: %w", ErrRollback, rollbackErr))
}

func rollbackOnPanic(tx *sql.Tx) {
	recovered := recover()
	if recovered == nil {
		return
	}
	rollbackErr := tx.Rollback()
	if rollbackErr == nil {
		panic(recovered)
	}
	panic(errors.Join(
		fmt.Errorf("panic in transaction: %v", recovered),
		fmt.Errorf("rollback: %w", rollbackErr),
	))
}
