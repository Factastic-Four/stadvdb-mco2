package txn

import (
	"errors"

	"stadvdb-mco2/internal/db"
)

// RetryOnDeadlock runs attempt and, when MySQL reports a deadlock (1213), runs it once
// more if opts.RetryDeadlock is set (ALGORITHMS C.11 step 5). A lock wait timeout (1205)
// and a deadlock whose rollback failed are returned as they are. undo runs after every
// deadlocked attempt, to take back what the rollback cannot.
func RetryOnDeadlock(opts Options, attempt func() error, undo func()) error {
	err := attempt()
	if !isRolledBackDeadlock(err) {
		return err
	}
	undo()
	if !opts.RetryDeadlock {
		return err
	}
	if opts.Retries != nil {
		*opts.Retries++
	}
	err = attempt()
	if isRolledBackDeadlock(err) {
		undo()
	}
	return err
}

func isRolledBackDeadlock(err error) bool {
	return db.IsDeadlock(err) && !errors.Is(err, db.ErrRollback)
}

func nothingToUndo() {}
