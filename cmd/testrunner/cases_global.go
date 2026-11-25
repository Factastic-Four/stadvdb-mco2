package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/fragment"
	"stadvdb-mco2/internal/harness"
)

const (
	globalMarkerLocation = 9209
	globalWritePause     = 150 * time.Millisecond
	globalWarmupWrites   = 3
	globalCrashPause     = time.Second
	globalClockSlack     = 5 * time.Second

	pendingRowsQuery     = `SELECT COUNT(*) FROM replication_log WHERE status = 'PENDING'`
	undeliveredRowsQuery = `SELECT COUNT(*) FROM replication_log WHERE status <> 'SENT'`
	markedRowsQuery      = `SELECT COUNT(*) FROM trips WHERE pu_location_id = ? AND updated_at >= ?`
	duplicateRowsQuery   = `SELECT COUNT(*) FROM (
		SELECT pickup_datetime FROM trips WHERE pu_location_id = ? AND updated_at >= ?
		GROUP BY pickup_datetime HAVING COUNT(*) > 1) AS duplicates`
)

// restartPlan is one way to bring a globally crashed cluster back. firstStopped goes
// down before the others so that rows are still PENDING when everything stops (B.4 test 8).
// The groups restart one after another; the nodes inside a group restart together.
type restartPlan struct {
	name         string
	firstStopped string
	groups       [][]string
}

var restartPlans = []restartPlan{
	{"central first", config.RoleFrag2,
		[][]string{{config.RoleCentral}, {config.RoleFrag2}, {config.RoleFrag3}}},
	{"fragments first", config.RoleCentral,
		[][]string{{config.RoleFrag2}, {config.RoleFrag3}, {config.RoleCentral}}},
	{"all at once", config.RoleFrag3,
		[][]string{{config.RoleCentral, config.RoleFrag2, config.RoleFrag3}}},
}

func planFor(run int) restartPlan {
	return restartPlans[run%len(restartPlans)]
}

// committedTrip is the last state a node acknowledged for a trip, plus the number of later
// writes that got no clear answer and so may or may not have committed.
type committedTrip struct {
	trip       harness.Trip
	unanswered int
}

type globalCrash struct {
	*session
	plan     restartPlan
	sequence *atomic.Int64

	ledger            sync.Mutex
	trips             map[int64]*committedTrip
	acknowledged      map[string]int
	unclearInsertions int
}

// newSequence starts from the clock, so a later testrunner process does not reuse the
// pickup_datetime values of an earlier one. It is never reset between runs.
func newSequence(start time.Time) *atomic.Int64 {
	sequence := &atomic.Int64{}
	sequence.Store(start.UnixMilli())
	return sequence
}

func globalCrashCase() func(context.Context, Env, *Recorder) error {
	var runs atomic.Int32
	sequence := newSequence(time.Now())
	return func(ctx context.Context, env Env, rec *Recorder) error {
		plan := planFor(int(runs.Add(1) - 1))
		return newGlobalCrash(ctx, env, rec, plan, sequence).run()
	}
}

func newGlobalCrash(
	ctx context.Context, env Env, rec *Recorder, plan restartPlan, sequence *atomic.Int64,
) *globalCrash {
	return &globalCrash{
		session:      newSession(ctx, env, rec, config.DefaultIsolationName),
		plan:         plan,
		sequence:     sequence,
		trips:        map[int64]*committedTrip{},
		acknowledged: map[string]int{},
	}
}

func (g *globalCrash) run() error {
	if g.env.Crash == nil {
		return errors.New("no crash controller")
	}
	defer g.bringAllUp()
	g.rec.Note("restart order: %s; stopped first: %s", g.plan.name, g.plan.firstStopped)
	g.rec.Note("limit: only the nodes stop and MySQL keeps running, so MySQL crash recovery " +
		"is not tested")
	since := time.Now().Add(-globalClockSlack).UTC()

	stopWriters := g.startWriters()
	crashErr := g.crashEverything()
	stopWriters()
	if crashErr != nil {
		return crashErr
	}
	g.noteWrites()

	restarted := time.Now()
	if err := g.restart(); err != nil {
		return err
	}
	if err := g.waitDelivered(); err != nil {
		return fmt.Errorf("outboxes did not empty after the restart: %w", err)
	}
	g.rec.Note("every replication_log row was delivered %.1f s after the restart began",
		time.Since(restarted).Seconds())
	return errors.Join(g.checkCommitted(), g.checkNoDuplicates(since), g.converge())
}

// writerMonths lists the months a node writes: its own, or both halves for Central.
func writerMonths(role string) []int {
	if role != config.RoleCentral {
		return fragment.MonthsOf(role)
	}
	return []int{fragment.MonthsOf(config.RoleFrag2)[0], fragment.MonthsOf(config.RoleFrag3)[0]}
}

// uniquePickup gives every insert of a run its own pickup_datetime, so a write that was
// applied twice shows up as two rows with the same value.
func uniquePickup(month int, sequence int64) string {
	return fmt.Sprintf("2025-%02d-%02d %02d:%02d:%02d",
		month, 1+sequence/86400%28, sequence/3600%24, sequence/60%60, sequence%60)
}

// mayHaveCommitted is false only for answers that prove the write was refused.
func mayHaveCommitted(response harness.Response) bool {
	if response.OK() {
		return false
	}
	return response.StatusCode != http.StatusServiceUnavailable &&
		response.StatusCode != http.StatusNotFound
}

func (g *globalCrash) insertMarked(role string, month int) (int64, bool) {
	sequence := g.sequence.Add(1)
	response := g.env.Client.Insert(g.ctx, g.url(role), g.level, 0, map[string]any{
		"taxi_type": 1, "pu_location_id": globalMarkerLocation, "fare_amount": 10,
		"pickup_datetime": uniquePickup(month, sequence),
	})
	g.track(response)

	g.ledger.Lock()
	defer g.ledger.Unlock()
	if !response.OK() || response.Body.Trip == nil {
		if mayHaveCommitted(response) {
			g.unclearInsertions++
		}
		return 0, false
	}
	trip := *response.Body.Trip
	g.trips[trip.TripID] = &committedTrip{trip: trip}
	g.acknowledged[role]++
	return trip.TripID, true
}

func (g *globalCrash) updateMarked(role string, tripID int64) {
	fare := float64(g.sequence.Add(1)%1000) + 20
	response := g.update(role, tripID, 0, fare)

	g.ledger.Lock()
	defer g.ledger.Unlock()
	if response.OK() && response.Body.Trip != nil {
		g.trips[tripID].trip = *response.Body.Trip
		g.acknowledged[role]++
		return
	}
	if mayHaveCommitted(response) {
		g.trips[tripID].unanswered++
	}
}

func (g *globalCrash) writeUntil(role string, stop <-chan struct{}) {
	months := writerMonths(role)
	for turn := 0; ; turn++ {
		if tripID, ok := g.insertMarked(role, months[turn%len(months)]); ok {
			g.updateMarked(role, tripID)
		}
		select {
		case <-stop:
			return
		case <-g.ctx.Done():
			return
		case <-time.After(globalWritePause):
		}
	}
}

// startWriters runs one writer per node at the same time and returns how to stop them.
func (g *globalCrash) startWriters() (stopWriters func()) {
	stop := make(chan struct{})
	var writers sync.WaitGroup
	for _, role := range harness.Roles {
		writers.Add(1)
		go func() {
			defer writers.Done()
			g.writeUntil(role, stop)
		}()
	}
	return func() {
		close(stop)
		writers.Wait()
	}
}

func (g *globalCrash) acknowledgedBy(role string) int {
	g.ledger.Lock()
	defer g.ledger.Unlock()
	return g.acknowledged[role]
}

func (g *globalCrash) waitWarmup() error {
	return harness.WaitUntil(g.ctx, func() (bool, error) {
		for _, role := range harness.Roles {
			if count := g.acknowledgedBy(role); count < globalWarmupWrites {
				return false, fmt.Errorf("%s acknowledged %d writes", role, count)
			}
		}
		return true, nil
	}, waitEvery, waitLimit)
}

func totalAcrossNodes(ctx context.Context, query string) (int, error) {
	total := 0
	for _, role := range harness.Roles {
		count, err := queryCount(ctx, role, query)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", role, err)
		}
		total += count
	}
	return total, nil
}

func (g *globalCrash) pause() error {
	select {
	case <-g.ctx.Done():
		return g.ctx.Err()
	case <-time.After(globalCrashPause):
		return nil
	}
}

func (g *globalCrash) changeTogether(roles []string, down bool) error {
	failures := make([]error, len(roles))
	var changes sync.WaitGroup
	for index, role := range roles {
		changes.Add(1)
		go func() {
			defer changes.Done()
			failures[index] = g.crash(role, down)
		}()
	}
	changes.Wait()
	return errors.Join(failures...)
}

// crashEverything stops all three nodes while the writers are still running.
func (g *globalCrash) crashEverything() error {
	if err := g.waitWarmup(); err != nil {
		return fmt.Errorf("writers did not start: %w", err)
	}
	if err := g.crash(g.plan.firstStopped, true); err != nil {
		return err
	}
	if err := g.pause(); err != nil {
		return err
	}
	var others []string
	for _, role := range harness.Roles {
		if role != g.plan.firstStopped {
			others = append(others, role)
		}
	}
	if err := g.changeTogether(others, true); err != nil {
		return err
	}
	if err := g.pause(); err != nil {
		return err
	}
	pending, err := totalAcrossNodes(g.ctx, pendingRowsQuery)
	if err != nil {
		return fmt.Errorf("count PENDING rows: %w", err)
	}
	g.rec.Note("all three nodes stopped with %d replication_log rows PENDING", pending)
	if pending == 0 {
		return errors.New("no row was PENDING at the crash, so recovery was not tested")
	}
	return nil
}

func (g *globalCrash) noteWrites() {
	g.ledger.Lock()
	defer g.ledger.Unlock()
	unanswered := g.unclearInsertions
	for _, committed := range g.trips {
		unanswered += committed.unanswered
	}
	g.rec.Note("acknowledged writes: central=%d frag2=%d frag3=%d; trips inserted: %d; "+
		"writes without a clear answer: %d",
		g.acknowledged[config.RoleCentral], g.acknowledged[config.RoleFrag2],
		g.acknowledged[config.RoleFrag3], len(g.trips), unanswered)
}

func (g *globalCrash) restart() error {
	for _, group := range g.plan.groups {
		if err := g.changeTogether(group, false); err != nil {
			return err
		}
		for _, role := range group {
			if err := g.waitNode(role); err != nil {
				return fmt.Errorf("%s did not come back: %w", role, err)
			}
		}
	}
	return nil
}

func (g *globalCrash) waitDelivered() error {
	return harness.WaitUntil(g.ctx, func() (bool, error) {
		left, err := totalAcrossNodes(g.ctx, undeliveredRowsQuery)
		if err == nil && left > 0 {
			err = fmt.Errorf("%d rows are not SENT", left)
		}
		return err == nil, err
	}, waitEvery, waitLimit)
}

// judgeCommitted fails when an acknowledged write is gone or the row holds a state that
// no write of this run explains.
func judgeCommitted(committed committedTrip, stored harness.Trip) error {
	want := committed.trip
	switch {
	case stored.Version < want.Version:
		return fmt.Errorf("lost committed write: stored %s, acknowledged %s",
			describeRow(stored), describeRow(want))
	case stored.Version > want.Version+committed.unanswered:
		return fmt.Errorf("unexplained version: stored %s, acknowledged %s with %d unclear writes",
			describeRow(stored), describeRow(want), committed.unanswered)
	case stored.Version == want.Version && stored.FareAmount != want.FareAmount:
		return fmt.Errorf("lost committed value: stored %s, acknowledged %s",
			describeRow(stored), describeRow(want))
	}
	return nil
}

func (g *globalCrash) checkTripCopies(committed committedTrip) error {
	roles, err := copiesOf(committed.trip)
	if err != nil {
		return err
	}
	var failures []error
	for _, role := range roles {
		stored, err := g.row(role, committed.trip.TripID)
		if err == nil {
			err = judgeCommitted(committed, stored)
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("trip %d on %s: %w", committed.trip.TripID, role, err))
		}
	}
	return errors.Join(failures...)
}

func (g *globalCrash) checkCommitted() error {
	g.ledger.Lock()
	defer g.ledger.Unlock()
	var failures []error
	for _, committed := range g.trips {
		failures = append(failures, g.checkTripCopies(*committed))
	}
	failed := errors.Join(failures...)
	if failed == nil {
		g.rec.Note("no committed write was lost: %d trips checked on both copies", len(g.trips))
	}
	return failed
}

// checkNoDuplicates also requires Central to hold every inserted trip of this run, so the
// duplicate query cannot pass just because it matched nothing.
func (g *globalCrash) checkNoDuplicates(since time.Time) error {
	g.ledger.Lock()
	inserted := len(g.trips)
	g.ledger.Unlock()

	marked, err := queryCount(g.ctx, config.RoleCentral, markedRowsQuery, globalMarkerLocation, since)
	if err != nil {
		return err
	}
	if marked < inserted {
		return fmt.Errorf("central holds %d rows of this run, want at least %d", marked, inserted)
	}
	for _, role := range harness.Roles {
		duplicates, err := queryCount(g.ctx, role, duplicateRowsQuery, globalMarkerLocation, since)
		if err != nil {
			return fmt.Errorf("duplicate check on %s: %w", role, err)
		}
		if duplicates != 0 {
			return fmt.Errorf("%s holds %d duplicated inserts", role, duplicates)
		}
	}
	g.rec.Note("no duplicate row on any node: %d marked rows on central for %d acknowledged inserts",
		marked, inserted)
	return nil
}
