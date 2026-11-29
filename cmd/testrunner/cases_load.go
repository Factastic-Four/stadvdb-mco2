package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sync"
	"time"

	"stadvdb-mco2/internal/harness"
)

const (
	loadClients    = 12
	loadDuration   = 20 * time.Second
	loadDrainLimit = 120 * time.Second
	drainPollEvery = 100 * time.Millisecond
	loadFareStep   = 1
	keptOtherError = 3
)

// loadMonths picks the hot trips: three in each half of the year.
var loadMonths = []int{1, 3, 5, 7, 9, 11}

// LoadStats are the numbers of one load run. Throughput counts the transactions the
// nodes committed and answered; pending_at_stop and drain_ms describe replication lag.
type LoadStats struct {
	TPSAll        float64 `json:"tps_all"`
	TPSWrites     float64 `json:"tps_writes"`
	Reads         int     `json:"reads"`
	Writes        int     `json:"writes"`
	Errors1213    int     `json:"errors_1213"`
	Errors1205    int     `json:"errors_1205"`
	Total409      int     `json:"total_409"`
	OtherErrors   int     `json:"other_errors"`
	PendingAtStop int64   `json:"pending_at_stop"`
	DrainMS       int64   `json:"drain_ms"`
}

type loadRun struct {
	*session
	lock     bool
	duration time.Duration

	counters     sync.Mutex
	stats        LoadStats
	committed    map[int64]int
	otherSamples []string
}

func loadCases() []Case {
	var all []Case
	variants := []struct {
		prefix, name string
		lock         bool
	}{
		{"V1", "mixed load", true},
		{"V1L", "mixed load, no row lock", false},
	}
	for _, variant := range variants {
		for _, level := range isolationLevels {
			all = append(all, Case{
				ID: variant.prefix + "-" + shortLevel(level), Kind: "load",
				Name: variant.name, Isolation: level, Run: loadCase(level, variant.lock),
			})
		}
	}
	return all
}

func loadCase(level string, lock bool) func(context.Context, Env, *Recorder) error {
	return func(ctx context.Context, env Env, rec *Recorder) error {
		load := newLoadRun(newSession(ctx, env, rec, level), lock, loadDuration)
		defer load.bringAllUp()
		return load.run()
	}
}

func newLoadRun(base *session, lock bool, duration time.Duration) *loadRun {
	return &loadRun{session: base, lock: lock, duration: duration, committed: map[int64]int{}}
}

func (load *loadRun) run() error {
	trips, err := load.hotTrips()
	if err != nil {
		return err
	}
	load.rec.Note("%d clients over %d nodes on %d hot trips for %s, half reads, half fare_delta writes, lock=%t",
		loadClients, len(harness.Roles), len(trips), load.duration, load.lock)

	started := time.Now()
	load.drive(trips, started.Add(load.duration))
	elapsed := time.Since(started)

	stopped := time.Now()
	pending, pendingErr := load.pendingRows()
	drainErr := load.drain()
	load.finishStats(elapsed, pending, time.Since(stopped))
	load.noteStats(elapsed)
	if drainErr != nil {
		return fmt.Errorf("replication did not drain within %s: %w", loadDrainLimit, drainErr)
	}
	return errors.Join(pendingErr, load.checkCopies(trips), load.noteLostUpdates(trips), load.checkWorkDone())
}

func (load *loadRun) hotTrips() ([]harness.Trip, error) {
	var trips []harness.Trip
	for _, month := range loadMonths {
		trip, err := load.freshTrip(month)
		if err != nil {
			return nil, err
		}
		trips = append(trips, trip)
	}
	return trips, nil
}

// operationFor alternates reads and writes and moves to the next trip after each pair,
// so every client reads and writes every hot trip.
func operationFor(client, turn, trips int) (write bool, trip int) {
	return turn%2 == 1, (client + turn/2) % trips
}

// drive runs the clients, spread over the nodes, until the deadline.
func (load *loadRun) drive(trips []harness.Trip, deadline time.Time) {
	var clients sync.WaitGroup
	for client := range loadClients {
		clients.Add(1)
		go func() {
			defer clients.Done()
			load.runClient(client, trips, deadline)
		}()
	}
	clients.Wait()
}

func (load *loadRun) runClient(client int, trips []harness.Trip, deadline time.Time) {
	role := harness.Roles[client%len(harness.Roles)]
	for turn := 0; time.Now().Before(deadline) && load.ctx.Err() == nil; turn++ {
		write, index := operationFor(client, turn, len(trips))
		tripID := trips[index].TripID
		if write {
			load.record(load.env.Client.UpdateWithLock(load.ctx, load.url(role), tripID, load.level,
				load.lock, map[string]any{"fare_delta": loadFareStep}), tripID, true)
			continue
		}
		load.record(load.env.Client.Read(load.ctx, load.url(role), tripID, load.level, 0), tripID, false)
	}
}

func (load *loadRun) record(response harness.Response, tripID int64, write bool) {
	load.rec.CountConflict(response)
	load.counters.Lock()
	defer load.counters.Unlock()
	switch {
	case response.OK() && write:
		load.stats.Writes++
		load.committed[tripID]++
	case response.OK():
		load.stats.Reads++
	case response.StatusCode == http.StatusConflict:
		load.countConflict(response)
	default:
		load.stats.OtherErrors++
		load.sampleOther(response)
	}
}

func (load *loadRun) countConflict(response harness.Response) {
	load.stats.Total409++
	if response.IsDeadlock() {
		load.stats.Errors1213++
	}
	if response.IsLockTimeout() {
		load.stats.Errors1205++
	}
}

func (load *loadRun) sampleOther(response harness.Response) {
	if len(load.otherSamples) < keptOtherError {
		load.otherSamples = append(load.otherSamples, fmt.Sprintf("HTTP %d %s", response.StatusCode, response.Error))
	}
}

func (load *loadRun) pendingRows() (int64, error) {
	var total int64
	for _, role := range harness.Roles {
		state, response, err := load.env.KnownStatus(load.ctx, role)
		if err := errors.Join(err, response.Err()); err != nil {
			return total, fmt.Errorf("status of %s: %w", role, err)
		}
		total += state.PendingOutbox
	}
	return total, nil
}

func (load *loadRun) drain() error {
	return harness.WaitUntil(load.ctx, func() (bool, error) {
		return harness.OutboxEmpty(load.ctx, load.env)
	}, drainPollEvery, loadDrainLimit)
}

func perSecond(count int, elapsed time.Duration) float64 {
	if elapsed <= 0 {
		return 0
	}
	return math.Round(float64(count)/elapsed.Seconds()*100) / 100
}

func (load *loadRun) finishStats(elapsed time.Duration, pending int64, drained time.Duration) {
	load.counters.Lock()
	defer load.counters.Unlock()
	load.stats.TPSAll = perSecond(load.stats.Reads+load.stats.Writes, elapsed)
	load.stats.TPSWrites = perSecond(load.stats.Writes, elapsed)
	load.stats.PendingAtStop = pending
	load.stats.DrainMS = drained.Milliseconds()
	load.rec.SetLoad(load.stats)
}

func (load *loadRun) noteStats(elapsed time.Duration) {
	stats := load.stats
	load.rec.Note("origin: %.2f committed tx/s (%.2f writes/s) over %.1f s",
		stats.TPSAll, stats.TPSWrites, elapsed.Seconds())
	load.rec.Note("replication lag: %d rows PENDING when the load stopped, drained in %d ms",
		stats.PendingAtStop, stats.DrainMS)
	for _, sample := range load.otherSamples {
		load.rec.Note("other error sample: %s", sample)
	}
}

func (load *loadRun) checkCopies(trips []harness.Trip) error {
	var tripIDs []int64
	for _, trip := range trips {
		tripIDs = append(tripIDs, trip.TripID)
	}
	report := harness.Converge(load.ctx, load.env, tripIDs)
	load.rec.SetConvergence(report)
	if !report.Converged {
		return fmt.Errorf("copies do not match: %v", report.Mismatches)
	}
	return nil
}

// lostUpdates compares the committed fare_delta writes with how far the fare moved.
func lostUpdates(before, final harness.Trip, committed int) int {
	applied := int(math.Round((final.FareAmount - before.FareAmount) / loadFareStep))
	return committed - applied
}

// noteLostUpdates records lost updates and never fails on them: without the row lock they
// are expected, and with it two copies of a trip can still overwrite each other (A.9).
func (load *loadRun) noteLostUpdates(trips []harness.Trip) error {
	lost, committed := 0, 0
	for _, before := range trips {
		final, err := load.row(harness.Roles[0], before.TripID)
		if err != nil {
			return err
		}
		load.rec.SetFinal(fmt.Sprintf("trip %d", before.TripID), describeRow(final))
		lost += lostUpdates(before, final, load.committed[before.TripID])
		committed += load.committed[before.TripID]
	}
	load.rec.Note("lost updates: %d of %d committed writes", lost, committed)
	return nil
}

func (load *loadRun) checkWorkDone() error {
	if load.stats.Reads == 0 || load.stats.Writes == 0 {
		return fmt.Errorf("the load did not run: %d reads and %d writes", load.stats.Reads, load.stats.Writes)
	}
	return nil
}
