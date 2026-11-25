package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/envfile"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/fragment"
	"stadvdb-mco2/internal/harness"
	"stadvdb-mco2/internal/peer"
)

const (
	waitEvery       = 250 * time.Millisecond
	waitLimit       = 60 * time.Second
	eventLimit      = 200
	overlapHoldMS   = 2000
	timeoutHoldMS   = 8000
	minOverlapped   = 3500 * time.Millisecond
	firstFare       = 21.5
	secondFare      = 33.25
	c3Month         = 3
	restoreDeadline = 90 * time.Second
)

type session struct {
	ctx     context.Context
	env     Env
	rec     *Recorder
	level   string
	started time.Time

	mutex     sync.Mutex
	ids       []int64
	committed int
}

func newSession(ctx context.Context, env Env, rec *Recorder, level string) *session {
	return &session{ctx: ctx, env: env, rec: rec, level: level, started: time.Now()}
}

func (s *session) url(role string) string {
	nodeURL, err := s.env.URL(role)
	if err != nil {
		s.rec.Note("%v", err)
	}
	return nodeURL
}

func (s *session) track(response harness.Response) {
	s.rec.CountConflict(response)
	if !response.OK() {
		return
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.committed++
	if response.Body.Trip != nil {
		s.ids = append(s.ids, response.Body.Trip.TripID)
	}
}

func (s *session) see(label string, response harness.Response) {
	value := fmt.Sprintf("%s: status=%d version=%d duration=%dms", label,
		response.StatusCode, response.Body.Version, response.Duration.Milliseconds())
	if trip := response.Body.Trip; trip != nil {
		value += fmt.Sprintf(" fare=%.2f", trip.FareAmount)
	}
	if response.Error != "" {
		value += " error=" + response.Error
	}
	s.rec.SeeValue(value)
}

func (s *session) insert(role string, month int) (harness.Trip, error) {
	response := s.env.Client.Insert(s.ctx, s.url(role), s.level, 0, map[string]any{
		"taxi_type": 1, "pu_location_id": 100, "fare_amount": 10,
		"pickup_datetime": fmt.Sprintf("2025-%02d-10 12:00:00", month),
	})
	s.track(response)
	return written(fmt.Sprintf("insert month %d on %s", month, role), response)
}

func (s *session) update(role string, id int64, holdMS int, fare float64) harness.Response {
	response := s.env.Client.Update(s.ctx, s.url(role), id, s.level, holdMS,
		map[string]any{"fare_amount": fare})
	s.track(response)
	return response
}

func written(label string, response harness.Response) (harness.Trip, error) {
	if err := response.Err(); err != nil {
		return harness.Trip{}, fmt.Errorf("%s: %w", label, err)
	}
	if response.Body.Trip == nil {
		return harness.Trip{}, fmt.Errorf("%s: answered without a trip", label)
	}
	return *response.Body.Trip, nil
}

func (s *session) row(role string, id int64) (harness.Trip, error) {
	response := s.env.Client.GetTrip(s.ctx, s.url(role), id)
	if err := response.Err(); err != nil {
		return harness.Trip{}, fmt.Errorf("trip %d on %s: %w", id, role, err)
	}
	if response.Body.Trip == nil {
		return harness.Trip{}, fmt.Errorf("trip %d on %s: no trip in the answer", id, role)
	}
	return *response.Body.Trip, nil
}

func sameRow(a, b harness.Trip) bool {
	a.UpdatedAt, b.UpdatedAt = "", ""
	return a == b
}

func describeRow(trip harness.Trip) string {
	return fmt.Sprintf("version=%d fare=%.2f", trip.Version, trip.FareAmount)
}

func copiesOf(trip harness.Trip) ([]string, error) {
	owner, err := fragment.Owner(fragment.Row{PickupMonth: trip.PickupMonth})
	return []string{config.RoleCentral, owner}, err
}

func (s *session) agreedRow(label string, trip harness.Trip) (harness.Trip, error) {
	roles, err := copiesOf(trip)
	if err != nil {
		return harness.Trip{}, err
	}
	var rows []harness.Trip
	for _, role := range roles {
		row, err := s.row(role, trip.TripID)
		if err != nil {
			return harness.Trip{}, err
		}
		s.rec.SetFinal(label+" "+role, describeRow(row))
		rows = append(rows, row)
	}
	if !sameRow(rows[0], rows[1]) {
		return rows[0], fmt.Errorf("%s: copies differ: %s vs %s", label,
			describeRow(rows[0]), describeRow(rows[1]))
	}
	return rows[0], nil
}

func (s *session) waitOutbox() error {
	return harness.WaitUntil(s.ctx, func() (bool, error) {
		return harness.OutboxEmpty(s.ctx, s.env)
	}, waitEvery, waitLimit)
}

func (s *session) freshTrip(month int) (harness.Trip, error) {
	trip, err := s.insert(config.RoleCentral, month)
	if err != nil {
		return trip, err
	}
	if err := s.waitOutbox(); err != nil {
		return trip, fmt.Errorf("replicate fresh trip %d: %w", trip.TripID, err)
	}
	_, err = s.agreedRow("setup", trip)
	return trip, err
}

func (s *session) bringAllUp() {
	if s.env.Crash == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), restoreDeadline)
	defer cancel()
	for _, role := range harness.Roles {
		if err := s.env.Crash.Up(ctx, role); err != nil {
			s.rec.Note("could not bring %s up: %v", role, err)
		}
	}
}

func (s *session) converge() error {
	if err := s.waitOutbox(); err != nil {
		return err
	}
	s.mutex.Lock()
	ids := uniqueIDs(s.ids)
	committed := s.committed
	s.mutex.Unlock()
	elapsed := time.Since(s.started).Seconds()
	s.rec.Note("committed %d write transactions in %.1f s (%.2f per second)",
		committed, elapsed, float64(committed)/elapsed)
	report := harness.Converge(s.ctx, s.env, ids)
	s.rec.SetConvergence(report)
	if !report.Converged {
		return fmt.Errorf("nodes did not converge: %s", strings.Join(report.Mismatches, "; "))
	}
	return nil
}

func uniqueIDs(ids []int64) []int64 {
	seen := map[int64]bool{}
	var unique []int64
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	return unique
}

func race(first, second func() harness.Response) (harness.Response, harness.Response) {
	run := func(call func() harness.Response) func(context.Context) harness.Outcome {
		return func(context.Context) harness.Outcome {
			return harness.Outcome{Response: call()}
		}
	}
	outcomes := harness.Concurrent(context.Background(), run(first), run(second))
	return outcomes[0].Response, outcomes[1].Response
}

func writeWriteCase(level string) func(context.Context, Env, *Recorder) error {
	return func(ctx context.Context, env Env, rec *Recorder) error {
		s := newSession(ctx, env, rec, level)
		defer s.bringAllUp()
		return errors.Join(
			s.sameNodeUpdates(),
			s.updateAndDelete(),
			s.acrossNodes(),
			s.waitingWriterTimesOut(),
			s.converge(),
		)
	}
}

func (s *session) racingUpdates(
	trip harness.Trip, secondRole string, holdMS int,
) (harness.Response, harness.Response) {
	return race(
		func() harness.Response {
			return s.update(config.RoleCentral, trip.TripID, holdMS, firstFare)
		},
		func() harness.Response {
			return s.update(secondRole, trip.TripID, holdMS, secondFare)
		},
	)
}

func (s *session) sameNodeUpdates() error {
	trip, err := s.freshTrip(c3Month)
	if err != nil {
		return err
	}
	first, second := s.racingUpdates(trip, config.RoleCentral, overlapHoldMS)
	s.see("same node update A", first)
	s.see("same node update B", second)
	if err := errors.Join(first.Err(), second.Err()); err != nil {
		return fmt.Errorf("same node updates: %w", err)
	}
	if slowest := max(first.Duration, second.Duration); slowest < minOverlapped {
		return fmt.Errorf("same node updates did not overlap: slowest took %v", slowest)
	}
	if err := s.waitOutbox(); err != nil {
		return err
	}
	final, err := s.agreedRow("same node", trip)
	if err != nil {
		return err
	}
	if final.Version != trip.Version+2 ||
		(final.FareAmount != firstFare && final.FareAmount != secondFare) {
		return fmt.Errorf("same node updates ended at %s", describeRow(final))
	}
	return nil
}

func (s *session) updateAndDelete() error {
	trip, err := s.freshTrip(c3Month)
	if err != nil {
		return err
	}
	updated, deleted := race(
		func() harness.Response {
			return s.update(config.RoleCentral, trip.TripID, overlapHoldMS, firstFare)
		},
		func() harness.Response {
			response := s.env.Client.Delete(
				s.ctx, s.url(config.RoleCentral), trip.TripID, s.level, overlapHoldMS)
			s.track(response)
			return response
		},
	)
	s.see("update beside delete", updated)
	s.see("soft delete", deleted)
	if err := checkUpdateAndDelete(trip.Version, updated, deleted); err != nil {
		return err
	}
	return s.expectDeleted(trip, deleted.Body.Version)
}

func checkUpdateAndDelete(start int, updated, deleted harness.Response) error {
	if err := deleted.Err(); err != nil {
		return fmt.Errorf("soft delete: %w", err)
	}
	expected := start + 1
	switch {
	case updated.OK():
		expected = start + 2
	case updated.StatusCode != http.StatusNotFound:
		return fmt.Errorf("update beside delete: %w", updated.Err())
	}
	if deleted.Body.Version != expected {
		return fmt.Errorf("delete ended at version %d, want %d", deleted.Body.Version, expected)
	}
	return nil
}

func (s *session) expectDeleted(trip harness.Trip, version int) error {
	if err := s.waitOutbox(); err != nil {
		return err
	}
	roles, err := copiesOf(trip)
	if err != nil {
		return err
	}
	for _, role := range roles {
		response := s.env.Client.GetTrip(s.ctx, s.url(role), trip.TripID)
		if response.StatusCode != http.StatusNotFound {
			return fmt.Errorf("trip %d is not deleted on %s: status %d",
				trip.TripID, role, response.StatusCode)
		}
		s.rec.SetFinal("update+delete "+role, fmt.Sprintf("deleted at version=%d", version))
	}
	return nil
}

func (s *session) acrossNodes() error {
	trip, err := s.freshTrip(c3Month)
	if err != nil {
		return err
	}
	roles, err := copiesOf(trip)
	if err != nil {
		return err
	}
	owner := roles[1]
	central, fragmentSide := s.racingUpdates(trip, owner, overlapHoldMS)
	s.see("across nodes, central", central)
	s.see("across nodes, "+owner, fragmentSide)
	if err := errors.Join(central.Err(), fragmentSide.Err()); err != nil {
		return fmt.Errorf("across nodes: %w", err)
	}
	if err := s.waitOutbox(); err != nil {
		return err
	}
	final, err := s.agreedRow("across nodes", trip)
	if err != nil {
		return err
	}
	s.noteSurvivor(final, owner)
	s.noteConflicts(trip.TripID)
	return nil
}

func (s *session) noteSurvivor(final harness.Trip, owner string) {
	writers := map[float64]string{firstFare: config.RoleCentral, secondFare: owner}
	s.rec.Note("across nodes: the write from %s survived (%s)",
		writers[final.FareAmount], describeRow(final))
}

func (s *session) noteConflicts(id int64) {
	secret := envfile.Lookup(envfile.Settings(), "CLUSTER_SECRET", "")
	client := peer.NewClient(config.Config{ClusterSecret: secret, PeerTimeout: defaultTimeout})
	var events []eventlog.Event
	path := fmt.Sprintf("/internal/events?limit=%d", eventLimit)
	_, err := client.Send(s.ctx, config.RoleCentral, s.url(config.RoleCentral),
		http.MethodGet, path, nil, &events)
	if err != nil {
		s.rec.Note("across nodes: conflict count unavailable: %v", err)
		return
	}
	count := 0
	for _, event := range events {
		if strings.Contains(event.Message, fmt.Sprintf("conflict trip %d ", id)) {
			count++
		}
	}
	s.rec.Note("across nodes: conflicts logged on central for trip %d: %d", id, count)
}

func (s *session) waitingWriterTimesOut() error {
	trip, err := s.freshTrip(c3Month)
	if err != nil {
		return err
	}
	first, second := s.racingUpdates(trip, config.RoleCentral, timeoutHoldMS)
	s.see("long hold update A", first)
	s.see("long hold update B", second)
	winner, loser, fare := first, second, firstFare
	if second.OK() {
		winner, loser, fare = second, first, secondFare
	}
	if !winner.OK() || !loser.IsLockTimeout() {
		return fmt.Errorf("long hold: want one success and one 1205, got %d %q and %d %q",
			first.StatusCode, first.Error, second.StatusCode, second.Error)
	}
	s.rec.Note("long hold: the waiting writer ended with 1205, as expected")
	if err := s.waitOutbox(); err != nil {
		return err
	}
	final, err := s.agreedRow("long hold", trip)
	if err != nil {
		return err
	}
	if final.Version != trip.Version+1 || final.FareAmount != fare {
		return fmt.Errorf("long hold ended at %s", describeRow(final))
	}
	return nil
}
