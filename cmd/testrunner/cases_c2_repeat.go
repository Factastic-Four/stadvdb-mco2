package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/harness"
)

const (
	repeatHoldMS   = 3000
	writerStagger  = time.Second
	writerWaitedAt = time.Second
	serializable   = "SERIALIZABLE"
)

// repeatRun is what one C2R run observed: two reads from one transaction and a writer
// that was sent between them.
type repeatRun struct {
	before             harness.Trip
	after              harness.Trip
	first              harness.Trip
	second             harness.Trip
	writerTook         time.Duration
	committedInBetween bool
}

func repeatableReadCases() []Case {
	var all []Case
	for _, level := range isolationLevels {
		all = append(all, Case{
			ID: "C2R-" + shortLevel(level), Kind: "concurrency",
			Name: "repeatable read", Isolation: level, Run: repeatableReadCase(level),
		})
	}
	return all
}

// repeatableReadCase is ALGORITHMS C.13 step 2: a reader on Central reads a row twice in
// one transaction, and a writer on Central updates the row during the hold in between.
func repeatableReadCase(level string) func(context.Context, Env, *Recorder) error {
	return func(ctx context.Context, env Env, rec *Recorder) error {
		s := newSession(ctx, env, rec, level)
		defer s.bringAllUp()
		before, err := s.freshTrip(c2Month)
		if err != nil {
			return err
		}
		return errors.Join(s.readTwiceAroundAWrite(before), s.converge())
	}
}

// readTwiceAroundAWrite starts the reader, then the writer. The reader cannot make its
// second read before its hold ends, so a writer answered before that moment committed
// between the two reads.
func (s *session) readTwiceAroundAWrite(before harness.Trip) error {
	after := changedBy(before)
	earliestSecondRead := time.Now().Add(repeatHoldMS * time.Millisecond)
	readerDone := make(chan harness.Response, 1)
	go func() {
		response := s.env.Client.ReadTwice(
			s.ctx, s.url(config.RoleCentral), before.TripID, s.level, repeatHoldMS)
		s.rec.CountConflict(response)
		readerDone <- response
	}()

	select {
	case <-time.After(writerStagger):
	case <-s.ctx.Done():
		<-readerDone
		return s.ctx.Err()
	}
	writer := s.env.Client.Update(s.ctx, s.url(config.RoleCentral), before.TripID, s.level, 0,
		map[string]any{"fare_amount": c2Fare, "pu_location_id": c2Location})
	writerAnswered := time.Now()
	s.track(writer)
	reader := <-readerDone
	s.see("repeat writer", writer)
	s.see("repeat reader", reader)

	if err := errors.Join(writer.Err(), reader.Err()); err != nil {
		return fmt.Errorf("reader or writer failed: %w", err)
	}
	if len(reader.Body.Reads) != 2 {
		return fmt.Errorf("the reader got %d reads, want 2", len(reader.Body.Reads))
	}
	if reader.Duration < repeatHoldMS*time.Millisecond {
		return fmt.Errorf("the reader took %v, so it did not hold between the reads", reader.Duration)
	}
	observed := repeatRun{
		before: before, after: after,
		first: reader.Body.Reads[0], second: reader.Body.Reads[1],
		writerTook: writer.Duration, committedInBetween: writerAnswered.Before(earliestSecondRead),
	}
	s.noteRepeat(observed)
	return errors.Join(
		judgeRepeat(s.level, observed),
		s.expectOnEveryNode("after the writer", before.TripID, &after))
}

// judgeRepeat applies the checks. REPEATABLE READ and SERIALIZABLE need equal reads.
// READ UNCOMMITTED and READ COMMITTED may differ. Every level except SERIALIZABLE, where
// the writer waits for the reader, needs the writer to have committed between the reads.
func judgeRepeat(level string, observed repeatRun) error {
	if !sameRow(observed.first, observed.before) {
		return fmt.Errorf("first read is %s, want the row before the writer, %s",
			describeColumns(observed.first), describeColumns(observed.before))
	}
	if !sameRow(observed.second, observed.before) && !sameRow(observed.second, observed.after) {
		return fmt.Errorf("second read is a half-applied row: %s", describeColumns(observed.second))
	}
	equal := sameRow(observed.first, observed.second)
	if !equal && (level == repeatableRead || level == serializable) {
		return fmt.Errorf("reads are not repeatable at %s: %s then %s",
			level, describeColumns(observed.first), describeColumns(observed.second))
	}
	if level != serializable && !observed.committedInBetween {
		return fmt.Errorf("the writer did not commit between the reads, so %s was not tested", level)
	}
	return nil
}

func (s *session) noteRepeat(observed repeatRun) {
	same := "the reads are equal"
	if !sameRow(observed.first, observed.second) {
		same = "the reads differ (non-repeatable read)"
	}
	waited := "did not wait"
	if observed.writerTook >= writerWaitedAt {
		waited = "waited"
	}
	s.rec.Note("first read: %s; second read: %s; %s",
		describeColumns(observed.first), describeColumns(observed.second), same)
	s.rec.Note("the writer %s (%d ms) and committed between the reads: %t",
		waited, observed.writerTook.Milliseconds(), observed.committedInBetween)
}
