package txn

import (
	"context"
	"database/sql"
)

// ReadTwice reads one trip twice inside one transaction, with the hold time between the
// two reads (ALGORITHMS C.13 step 2). Nothing is held after the second read.
func ReadTwice(ctx context.Context, d *sql.DB, opts Options, tripID int64) ([]Trip, error) {
	if err := validate(opts, tripID); err != nil {
		return nil, err
	}
	between := opts.Hold
	opts.Hold = 0

	var reads []Trip
	err := run(ctx, d, "read", opts, func(tx *sql.Tx) error {
		first, err := selectTrip(ctx, tx, tripID, false)
		if err != nil {
			return err
		}
		if err := hold(ctx, between); err != nil {
			return err
		}
		second, err := selectTrip(ctx, tx, tripID, false)
		if err != nil {
			return err
		}
		reads = []Trip{first, second}
		return nil
	}, nothingToUndo)
	if err != nil {
		return nil, err
	}
	return reads, nil
}
