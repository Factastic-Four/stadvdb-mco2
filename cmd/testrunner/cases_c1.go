package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/harness"
)

const c1StaggerDelay = 250 * time.Millisecond

func concurrentReadsCase(level string) func(context.Context, Env, *Recorder) error {
	return func(ctx context.Context, env Env, rec *Recorder) error {
		session := newSession(ctx, env, rec, level)
		defer session.bringAllUp()
		return errors.Join(
			session.sameNodeReads(),
			session.readDuringHeldRead(),
			session.acrossNodeReads(),
			session.converge(),
		)
	}
}

func (s *session) read(role string, tripID int64, holdMillis int) harness.Response {
	response := s.env.Client.Read(s.ctx, s.url(role), tripID, s.level, holdMillis)
	s.rec.CountConflict(response)
	return response
}

func (s *session) sameNodeReads() error {
	trip, err := s.freshTrip(c3Month)
	if err != nil {
		return err
	}
	started := time.Now()
	first, second := race(
		func() harness.Response { return s.read(config.RoleCentral, trip.TripID, overlapHoldMS) },
		func() harness.Response { return s.read(config.RoleCentral, trip.TripID, overlapHoldMS) },
	)
	elapsed := time.Since(started)
	s.see("same node read A", first)
	s.see("same node read B", second)
	if err := checkConcurrentReads(trip, elapsed, []harness.Response{first, second}); err != nil {
		return fmt.Errorf("same node reads: %w", err)
	}
	s.rec.SetFinal("same node reads", describeRow(*first.Body.Trip))
	s.rec.Note("same node reads overlapped in %dms without blocking", elapsed.Milliseconds())
	return nil
}

func (s *session) readDuringHeldRead() error {
	trip, err := s.freshTrip(c3Month)
	if err != nil {
		return err
	}
	heldChannel := make(chan harness.Response, 1)
	go func() {
		heldChannel <- s.read(config.RoleCentral, trip.TripID, overlapHoldMS)
	}()

	select {
	case <-time.After(c1StaggerDelay):
	case <-s.ctx.Done():
		return s.ctx.Err()
	}

	immediate := s.read(config.RoleCentral, trip.TripID, 0)
	held := <-heldChannel
	s.see("held read", held)
	s.see("concurrent immediate read", immediate)

	if err := checkReadResponses(trip, []harness.Response{held, immediate}); err != nil {
		return fmt.Errorf("read during held read: %w", err)
	}
	holdDuration := time.Duration(overlapHoldMS) * time.Millisecond
	if immediate.Duration >= holdDuration {
		return fmt.Errorf("immediate read blocked for %v while held read was open (hold=%v)",
			immediate.Duration, holdDuration)
	}
	s.rec.SetFinal("held vs immediate read", describeRow(*immediate.Body.Trip))
	s.rec.Note("immediate read completed in %dms while held read took %dms",
		immediate.Duration.Milliseconds(), held.Duration.Milliseconds())
	return nil
}

func (s *session) acrossNodeReads() error {
	trip, err := s.freshTrip(c3Month)
	if err != nil {
		return err
	}
	roles := []string{config.RoleCentral, config.RoleFrag2, config.RoleFrag3}
	calls := make([]func(context.Context) harness.Outcome, len(roles))
	for i, role := range roles {
		currentRole := role
		calls[i] = func(context.Context) harness.Outcome {
			return harness.Outcome{Response: s.read(currentRole, trip.TripID, overlapHoldMS)}
		}
	}

	started := time.Now()
	outcomes := harness.Concurrent(context.Background(), calls...)
	elapsed := time.Since(started)

	responses := make([]harness.Response, len(outcomes))
	for i, role := range roles {
		responses[i] = outcomes[i].Response
		s.see("across nodes read "+role, responses[i])
	}
	if err := checkConcurrentReads(trip, elapsed, responses); err != nil {
		return fmt.Errorf("across nodes reads: %w", err)
	}
	s.rec.SetFinal("across nodes reads", describeRow(*responses[0].Body.Trip))
	s.rec.Note("reads across %s overlapped in %dms", strings.Join(roles, ", "), elapsed.Milliseconds())
	return nil
}

func checkConcurrentReads(
	expected harness.Trip, elapsed time.Duration, responses []harness.Response,
) error {
	if err := checkReadResponses(expected, responses); err != nil {
		return err
	}
	if elapsed >= minOverlapped {
		return fmt.Errorf("concurrent reads serialized (%v >= %v)", elapsed, minOverlapped)
	}
	return nil
}

func checkReadResponses(expected harness.Trip, responses []harness.Response) error {
	for i, response := range responses {
		if err := response.Err(); err != nil {
			return fmt.Errorf("reader %d failed: %w", i+1, err)
		}
		if response.Body.Trip == nil {
			return fmt.Errorf("reader %d answered without a trip", i+1)
		}
		if !sameRow(*response.Body.Trip, expected) {
			return fmt.Errorf("reader %d saw %s, want %s",
				i+1, describeRow(*response.Body.Trip), describeRow(expected))
		}
	}
	return nil
}
