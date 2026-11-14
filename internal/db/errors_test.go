package db

import (
	"errors"
	"fmt"
	"testing"

	"github.com/go-sql-driver/mysql"
)

func TestErrorClassification(t *testing.T) {
	deadlock := &mysql.MySQLError{Number: 1213, Message: "deadlock"}
	timeout := &mysql.MySQLError{Number: 1205, Message: "lock wait timeout"}
	duplicate := &mysql.MySQLError{Number: 1062, Message: "duplicate"}
	cases := []struct {
		name                        string
		err                         error
		deadlock, timeout, conflict bool
	}{
		{"nil", nil, false, false, false},
		{"plain", errors.New("boom"), false, false, false},
		{"deadlock", deadlock, true, false, true},
		{"timeout", timeout, false, true, true},
		{"other mysql", duplicate, false, false, false},
		{"wrapped deadlock", fmt.Errorf("update: %w", deadlock), true, false, true},
		{"wrapped twice", fmt.Errorf("a: %w", fmt.Errorf("b: %w", timeout)), false, true, true},
		{"joined", errors.Join(errors.New("x"), deadlock), true, false, true},
	}
	for _, c := range cases {
		if got := IsDeadlock(c.err); got != c.deadlock {
			t.Errorf("%s: IsDeadlock = %v, want %v", c.name, got, c.deadlock)
		}
		if got := IsLockWaitTimeout(c.err); got != c.timeout {
			t.Errorf("%s: IsLockWaitTimeout = %v, want %v", c.name, got, c.timeout)
		}
		if got := IsConflict(c.err); got != c.conflict {
			t.Errorf("%s: IsConflict = %v, want %v", c.name, got, c.conflict)
		}
	}
}

func TestSentinelErrorsAreDistinct(t *testing.T) {
	wrapped := fmt.Errorf("trip 5: %w", ErrNotFound)
	if !errors.Is(wrapped, ErrNotFound) || errors.Is(wrapped, ErrNodeDown) {
		t.Error("ErrNotFound should match only itself")
	}
	if errors.Is(ErrNodeDown, ErrNotImplemented) {
		t.Error("ErrNodeDown should not match ErrNotImplemented")
	}
}
