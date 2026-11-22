package txn

import (
	"errors"
	"fmt"

	"stadvdb-mco2/internal/db"
)

var (
	ErrInvalid     = errors.New("invalid request")
	ErrDeadlock    = errors.New("deadlock")
	ErrLockTimeout = errors.New("lock wait timeout")
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

func IsConflict(err error) bool {
	return errors.Is(err, ErrDeadlock) || errors.Is(err, ErrLockTimeout)
}

func classify(err error) error {
	switch {
	case err == nil:
		return nil
	case db.IsDeadlock(err):
		return fmt.Errorf("%w: %w", ErrDeadlock, err)
	case db.IsLockWaitTimeout(err):
		return fmt.Errorf("%w: %w", ErrLockTimeout, err)
	}

	return err
}
