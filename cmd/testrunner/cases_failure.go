package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/fragment"
	"stadvdb-mco2/internal/harness"
)

const (
	streamPause   = 250 * time.Millisecond
	pendingSettle = 3 * time.Second
	outageFare    = 44.5
	streamFare    = 55.5
)

type ledgerEntry struct {
	writer string
	trip   harness.Trip
}

type outage struct {
	*session
	down          string
	checkRecovery bool
	ledger        []ledgerEntry
}

func targetOf(writer string, trip harness.Trip) string {
	if writer != config.RoleCentral {
		return config.RoleCentral
	}
	owner, err := fragment.Owner(fragment.Row{PickupMonth: trip.PickupMonth})
	if err != nil {
		return ""
	}
	return owner
}

func (o *outage) log(writer string, trip harness.Trip) {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	o.ledger = append(o.ledger, ledgerEntry{writer, trip})
}

func (o *outage) entries() []ledgerEntry {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	return append([]ledgerEntry{}, o.ledger...)
}

func (o *outage) heldFor(writer string) int {
	count := 0
	for _, entry := range o.entries() {
		if entry.writer == writer && targetOf(writer, entry.trip) == o.down {
			count++
		}
	}
	return count
}

func (o *outage) insertLogged(writer string, month int) (harness.Trip, error) {
	trip, err := o.insert(writer, month)
	if err == nil {
		o.log(writer, trip)
	}
	return trip, err
}

func (o *outage) updateLogged(writer string, id int64, fare float64) error {
	response := o.update(writer, id, 0, fare)
	trip, err := written(fmt.Sprintf("update trip %d on %s", id, writer), response)
	if err == nil {
		o.log(writer, trip)
	}
	return err
}

func streamMonths(role, down string) []int {
	if role != config.RoleCentral {
		return fragment.MonthsOf(role)
	}
	return fragment.MonthsOf(down)
}

func (o *outage) streamOnce(role string, month int) error {
	trip, err := o.insertLogged(role, month)
	if err != nil {
		return err
	}
	return o.updateLogged(role, trip.TripID, streamFare)
}

func (o *outage) stream(role string, stop <-chan struct{}) error {
	months := streamMonths(role, o.down)
	for turn := 0; ; turn++ {
		if err := o.streamOnce(role, months[turn%len(months)]); err != nil {
			return fmt.Errorf("steady stream: %w", err)
		}
		select {
		case <-stop:
			return nil
		case <-o.ctx.Done():
			return o.ctx.Err()
		case <-time.After(streamPause):
		}
	}
}

func (o *outage) upRoles() []string {
	var roles []string
	for _, role := range harness.Roles {
		if role != o.down {
			roles = append(roles, role)
		}
	}
	return roles
}

func (o *outage) startStreams() (finish func() error) {
	stop := make(chan struct{})
	results := make(chan error)
	for _, role := range o.upRoles() {
		go func() { results <- o.stream(role, stop) }()
	}
	return func() error {
		close(stop)
		var failures []error
		for range o.upRoles() {
			failures = append(failures, <-results)
		}
		return errors.Join(failures...)
	}
}

func (o *outage) writeCentralDown(seeds []harness.Trip) error {
	var failures []error
	for index, role := range []string{config.RoleFrag2, config.RoleFrag3} {
		inserted, err := o.insertLogged(role, fragment.MonthsOf(role)[0])
		o.rec.SeeValue(fmt.Sprintf("insert on %s: %s", role, describeRow(inserted)))
		failures = append(failures, err, o.updateLogged(role, seeds[index].TripID, outageFare))
	}
	return errors.Join(failures...)
}

func (o *outage) writeFragmentDown(seeds []harness.Trip) error {
	var failures []error
	for _, month := range fragment.MonthsOf(o.down) {
		inserted, err := o.insertLogged(config.RoleCentral, month)
		o.rec.SeeValue(fmt.Sprintf("insert month %d on central: %s", month, describeRow(inserted)))
		failures = append(failures, err)
	}
	failures = append(failures, o.updateLogged(config.RoleCentral, seeds[0].TripID, outageFare))
	return errors.Join(failures...)
}

func (o *outage) writersToDown() []string {
	if o.down == config.RoleCentral {
		return []string{config.RoleFrag2, config.RoleFrag3}
	}
	return []string{config.RoleCentral}
}

func (o *outage) checkPending() error {
	for _, check := range []string{"first", "after a pause"} {
		for _, writer := range o.writersToDown() {
			held := o.heldFor(writer)
			state, response := o.env.Client.Status(o.ctx, o.url(writer))
			if err := response.Err(); err != nil {
				return fmt.Errorf("status of %s: %w", writer, err)
			}
			if held == 0 || state.PendingOutbox < int64(held) {
				return fmt.Errorf("%s check: %s wrote %d rows for %s but has %d PENDING",
					check, writer, held, o.down, state.PendingOutbox)
			}
			o.rec.SeeValue(fmt.Sprintf("%s check: %s pending=%d, rows for %s=%d",
				check, writer, state.PendingOutbox, o.down, held))
		}
		select {
		case <-o.ctx.Done():
			return o.ctx.Err()
		case <-time.After(pendingSettle):
		}
	}
	return nil
}

func latest(entries []ledgerEntry) map[int64]ledgerEntry {
	newest := map[int64]ledgerEntry{}
	for _, entry := range entries {
		if entry.trip.Version >= newest[entry.trip.TripID].trip.Version {
			newest[entry.trip.TripID] = entry
		}
	}
	return newest
}

func (o *outage) delivered(during []ledgerEntry) (int, error) {
	var failures []error
	arrived := map[int64]bool{}
	for id, entry := range latest(o.entries()) {
		target := targetOf(entry.writer, entry.trip)
		row, err := o.row(target, id)
		if err == nil && !sameRow(row, entry.trip) {
			err = fmt.Errorf("trip %d on %s is %s, want %s",
				id, target, describeRow(row), describeRow(entry.trip))
		}
		arrived[id] = err == nil
		failures = append(failures, err)
	}
	count := 0
	for _, entry := range during {
		if arrived[entry.trip.TripID] {
			count++
		}
	}
	return count, errors.Join(failures...)
}

func (o *outage) seed(months []int) ([]harness.Trip, error) {
	var seeds []harness.Trip
	for _, month := range months {
		trip, err := o.freshTrip(month)
		if err != nil {
			return nil, err
		}
		seeds = append(seeds, trip)
	}
	return seeds, nil
}

func (o *outage) recover(seeds []harness.Trip, during []ledgerEntry, restored time.Time) error {
	waitErr := o.waitOutbox()
	seconds := time.Since(restored).Seconds()
	count, deliveryErr := o.delivered(during)
	o.rec.Note("rows written during the outage: %d (%d held for %s); rows delivered: %d; "+
		"seconds until the outboxes were empty: %.1f",
		len(during), o.heldIn(during), o.down, count, seconds)
	failures := []error{waitErr, deliveryErr}
	for _, seed := range seeds {
		_, err := o.agreedRow(fmt.Sprintf("trip %d", seed.TripID), seed)
		failures = append(failures, err)
	}
	return errors.Join(append(failures, o.converge())...)
}

func (o *outage) heldIn(entries []ledgerEntry) int {
	count := 0
	for _, entry := range entries {
		if targetOf(entry.writer, entry.trip) == o.down {
			count++
		}
	}
	return count
}

func (o *outage) run(months []int, write func([]harness.Trip) error) error {
	if o.env.Crash == nil {
		return errors.New("no crash controller")
	}
	defer o.bringAllUp()
	seeds, err := o.seed(months)
	if err != nil {
		return err
	}
	if err := o.env.Crash.Down(o.ctx, o.down); err != nil {
		return fmt.Errorf("stop %s: %w", o.down, err)
	}
	finish := o.startStreams()
	writeErr := write(seeds)
	pendingErr := o.checkPending()
	during := o.entries()
	restored := time.Now()
	restartErr := o.env.Crash.Up(o.ctx, o.down)
	streamErr := finish()
	outageErr := errors.Join(writeErr, pendingErr, streamErr)
	if restartErr != nil {
		return errors.Join(outageErr, fmt.Errorf("restart %s: %w", o.down, restartErr))
	}
	recoveryErr := o.recover(seeds, during, restored)
	if o.checkRecovery {
		return errors.Join(outageErr, recoveryErr)
	}
	if recoveryErr != nil {
		o.rec.Note("recovery problem, judged by the paired case: %v", recoveryErr)
	}
	return outageErr
}

func newOutage(
	ctx context.Context, env Env, rec *Recorder, down string, checkRecovery bool,
) *outage {
	return &outage{
		session:       newSession(ctx, env, rec, config.DefaultIsolationName),
		down:          down,
		checkRecovery: checkRecovery,
	}
}

func centralOutage(checkRecovery bool) func(context.Context, Env, *Recorder) error {
	return func(ctx context.Context, env Env, rec *Recorder) error {
		o := newOutage(ctx, env, rec, config.RoleCentral, checkRecovery)
		months := []int{
			fragment.MonthsOf(config.RoleFrag2)[0], fragment.MonthsOf(config.RoleFrag3)[0],
		}
		return o.run(months, o.writeCentralDown)
	}
}

func fragmentOutage(checkRecovery bool) func(context.Context, Env, *Recorder) error {
	return func(ctx context.Context, env Env, rec *Recorder) error {
		o := newOutage(ctx, env, rec, config.RoleFrag2, checkRecovery)
		return o.run(fragment.MonthsOf(config.RoleFrag2)[:1], o.writeFragmentDown)
	}
}

func failureCase(id string) func(context.Context, Env, *Recorder) error {
	return map[string]func(context.Context, Env, *Recorder) error{
		"F1": centralOutage(false), "F2": centralOutage(true),
		"F3": fragmentOutage(false), "F4": fragmentOutage(true),
	}[id]
}
