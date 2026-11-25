package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/envfile"
	"stadvdb-mco2/internal/harness"
	"stadvdb-mco2/internal/peer"
)

const (
	ablationLocation = 200
	firstDelta       = 5.0
	secondDelta      = 7.0
)

var ablationLevels = []string{"READ COMMITTED", "REPEATABLE READ"}

type combination func(s *ablation, trip harness.Trip) ([]harness.Response, bool, error)

type ablation struct {
	*session
	lock   bool
	client *peer.Client
}

func ablationCases() []Case {
	scenarios := []struct {
		id, name string
		run      combination
	}{
		{"A1", "two updates, lock on and off", (*ablation).twoUpdates},
		{"A2", "two fare deltas, lock on and off", (*ablation).twoDeltas},
	}
	var all []Case
	for _, scenario := range scenarios {
		for _, level := range ablationLevels {
			all = append(all, Case{
				ID:   fmt.Sprintf("%s-%s", scenario.id, shortLevel(level)),
				Kind: "ablation", Name: scenario.name, Isolation: level,
				Run: ablationRun(level, scenario.run),
			})
		}
	}
	return all
}

func ablationRun(level string, run combination) func(context.Context, Env, *Recorder) error {
	return func(ctx context.Context, env Env, rec *Recorder) error {
		secret := envfile.Lookup(envfile.Settings(), "CLUSTER_SECRET", "")
		a := &ablation{
			session: newSession(ctx, env, rec, level),
			client: peer.NewClient(
				config.Config{ClusterSecret: secret, PeerTimeout: defaultTimeout}),
		}
		var failures []error
		for _, lock := range []bool{true, false} {
			a.lock = lock
			failures = append(failures, a.combine(run))
		}
		return errors.Join(append(failures, a.converge())...)
	}
}

func (a *ablation) label() string {
	state := "on"
	if !a.lock {
		state = "off"
	}
	return fmt.Sprintf("%s lock=%s", shortLevel(a.level), state)
}

func (a *ablation) combine(run combination) error {
	trip, err := a.freshTrip(c3Month)
	if err != nil {
		return fmt.Errorf("%s: %w", a.label(), err)
	}
	responses, lost, err := run(a, trip)
	if err != nil {
		return fmt.Errorf("%s: %w", a.label(), err)
	}
	final, err := a.agreedRow(a.label(), trip)
	if err != nil {
		return err
	}
	deadlocks, timeouts := 0, 0
	for _, response := range responses {
		if response.IsDeadlock() {
			deadlocks++
		}
		if response.IsLockTimeout() {
			timeouts++
		}
	}
	a.rec.Note("%s: fare=%.2f location=%d version=%d deadlocks=%d lock_timeouts=%d lost=%t",
		a.label(), final.FareAmount, final.PULocationID, final.Version, deadlocks, timeouts, lost)
	return nil
}

func (a *ablation) write(id int64, fields map[string]any) harness.Response {
	query := url.Values{}
	query.Set("isolation", a.level)
	query.Set("hold_ms", strconv.Itoa(overlapHoldMS))
	query.Set("lock", strconv.FormatBool(a.lock))
	query.Set("retry", "false")
	path := fmt.Sprintf("/api/trips/%d/update?%s", id, query.Encode())
	var body harness.Body
	started := time.Now()
	code, err := a.client.Send(a.ctx, config.RoleCentral, a.url(config.RoleCentral),
		http.MethodPost, path, fields, &body)
	response := harness.Response{StatusCode: code, Body: body, Duration: time.Since(started)}
	if err != nil {
		response.Error = err.Error()
		var peerErr *peer.Error
		if errors.As(err, &peerErr) && peerErr.Status > 0 {
			response.Error = peerErr.Message
		}
	}
	a.track(response)
	return response
}

func (a *ablation) concurrentWrites(
	id int64, first, second map[string]any,
) ([]harness.Response, error) {
	one, two := race(
		func() harness.Response { return a.write(id, first) },
		func() harness.Response { return a.write(id, second) },
	)
	a.see(a.label()+" write A", one)
	a.see(a.label()+" write B", two)
	for _, response := range []harness.Response{one, two} {
		if !response.OK() && !response.IsDeadlock() && !response.IsLockTimeout() {
			return nil, response.Err()
		}
	}
	return []harness.Response{one, two}, a.waitOutbox()
}

func successes(responses []harness.Response) int {
	count := 0
	for _, response := range responses {
		if response.OK() {
			count++
		}
	}
	return count
}

func (a *ablation) twoUpdates(trip harness.Trip) ([]harness.Response, bool, error) {
	responses, err := a.concurrentWrites(trip.TripID,
		map[string]any{"fare_amount": firstFare},
		map[string]any{"pu_location_id": ablationLocation})
	if err != nil {
		return nil, false, err
	}
	final, err := a.row(config.RoleCentral, trip.TripID)
	lost := final.Version != trip.Version+successes(responses) ||
		(responses[0].OK() && final.FareAmount != firstFare) ||
		(responses[1].OK() && final.PULocationID != ablationLocation)
	return responses, lost, err
}

func (a *ablation) twoDeltas(trip harness.Trip) ([]harness.Response, bool, error) {
	responses, err := a.concurrentWrites(trip.TripID,
		map[string]any{"fare_delta": firstDelta},
		map[string]any{"fare_delta": secondDelta})
	if err != nil {
		return nil, false, err
	}
	expected := trip.FareAmount
	for index, delta := range []float64{firstDelta, secondDelta} {
		if responses[index].OK() {
			expected += delta
		}
	}
	final, err := a.row(config.RoleCentral, trip.TripID)
	a.rec.SeeValue(fmt.Sprintf("%s: want fare=%.2f, got %.2f",
		a.label(), expected, final.FareAmount))
	return responses, final.FareAmount != expected, err
}
