package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/harness"
)

const (
	c2Month         = 3
	c2Location      = 177
	c2Fare          = 41.5
	writerHoldMS    = 3000
	readerStagger   = time.Second
	readUncommitted = "READ UNCOMMITTED"
	readCommitted   = "READ COMMITTED"
	repeatableRead  = "REPEATABLE READ"
)

// sight is what a reader saw of the row the writer was changing.
type sight string

const (
	sawOld      sight = "the old row"
	sawNew      sight = "the new row"
	sawNotFound sight = "not found"
	sawMixed    sight = "a half-applied row"
	sawError    sight = "an error"
)

type observation struct {
	role         string
	saw          sight
	response     harness.Response
	beforeCommit bool
}

// heldWrite describes one writer that keeps its transaction open while readers read.
// after is nil when the writer deletes the row.
type heldWrite struct {
	label  string
	before harness.Trip
	after  *harness.Trip
	write  func() harness.Response
}

// readWriteCase is C2: one writer on Central holds its transaction open while a reader on
// every node reads the same trip, first with an update and then with a delete.
func readWriteCase(level string) func(context.Context, Env, *Recorder) error {
	return func(ctx context.Context, env Env, rec *Recorder) error {
		s := newSession(ctx, env, rec, level)
		defer s.bringAllUp()
		updated, err := s.freshTrip(c2Month)
		if err != nil {
			return err
		}
		deleted, err := s.freshTrip(c2Month)
		if err != nil {
			return err
		}
		return errors.Join(s.updateWithReaders(updated), s.deleteWithReaders(deleted), s.converge())
	}
}

func changedBy(before harness.Trip) harness.Trip {
	after := before
	after.FareAmount, after.PULocationID, after.Version = c2Fare, c2Location, before.Version+1
	return after
}

func (s *session) updateWithReaders(before harness.Trip) error {
	after := changedBy(before)
	writer, err := s.readWhileWriting(heldWrite{
		label: "update", before: before, after: &after,
		write: func() harness.Response {
			response := s.env.Client.Update(s.ctx, s.url(config.RoleCentral), before.TripID, s.level,
				writerHoldMS, map[string]any{"fare_amount": c2Fare, "pu_location_id": c2Location})
			s.track(response)
			return response
		},
	})
	if writer.Body.Trip == nil {
		return errors.Join(err, errors.New("the update answered without a trip"))
	}
	if !sameRow(*writer.Body.Trip, after) {
		return errors.Join(err, fmt.Errorf("the writer got %s, want %s",
			describeColumns(*writer.Body.Trip), describeColumns(after)))
	}
	return errors.Join(err, s.expectOnEveryNode("after the update", before.TripID, &after))
}

func (s *session) deleteWithReaders(before harness.Trip) error {
	writer, err := s.readWhileWriting(heldWrite{
		label: "delete", before: before,
		write: func() harness.Response {
			response := s.env.Client.Delete(
				s.ctx, s.url(config.RoleCentral), before.TripID, s.level, writerHoldMS)
			s.track(response)
			return response
		},
	})
	if !writer.OK() {
		return err
	}
	return errors.Join(err,
		s.expectDeleted(before, writer.Body.Version),
		s.expectOnEveryNode("after the delete", before.TripID, nil))
}

// readWhileWriting starts the writer, lets it take its lock, then reads on every node.
// The writer cannot commit earlier than its hold, so an answer received before that
// moment was certainly produced while the change was uncommitted.
func (s *session) readWhileWriting(held heldWrite) (harness.Response, error) {
	earliestCommit := time.Now().Add(writerHoldMS * time.Millisecond)
	writerDone := make(chan harness.Response, 1)
	go func() { writerDone <- held.write() }()

	select {
	case <-time.After(readerStagger):
	case <-s.ctx.Done():
		return <-writerDone, s.ctx.Err()
	}
	observations := s.readOnEveryNode(held, earliestCommit)
	writer := <-writerDone
	s.see(held.label+" writer", writer)

	if err := writer.Err(); err != nil {
		return writer, fmt.Errorf("%s writer: %w", held.label, err)
	}
	if writer.Duration < writerHoldMS*time.Millisecond {
		return writer, fmt.Errorf("%s writer took %v, so it did not hold its transaction", held.label, writer.Duration)
	}
	return writer, s.judgeObservations(held, observations)
}

func (s *session) readOnEveryNode(held heldWrite, earliestCommit time.Time) []observation {
	observations := make([]observation, len(harness.Roles))
	calls := make([]func(context.Context) harness.Outcome, len(harness.Roles))
	for index, role := range harness.Roles {
		calls[index] = func(context.Context) harness.Outcome {
			response := s.read(role, held.before.TripID, 0)
			observations[index] = observation{
				role: role, response: response,
				saw:          classifyRead(response, held.before, held.after),
				beforeCommit: time.Now().Before(earliestCommit),
			}
			return harness.Outcome{Response: response}
		}
	}
	harness.Concurrent(s.ctx, calls...)
	return observations
}

func classifyRead(response harness.Response, before harness.Trip, after *harness.Trip) sight {
	switch {
	case response.StatusCode == http.StatusNotFound:
		return sawNotFound
	case !response.OK() || response.Body.Trip == nil:
		return sawError
	case sameRow(*response.Body.Trip, before):
		return sawOld
	case after != nil && sameRow(*response.Body.Trip, *after):
		return sawNew
	}
	return sawMixed
}

// judgeRead applies the C2 checks to one reader. Only READ UNCOMMITTED may see a change
// before the writer commits. READ COMMITTED and REPEATABLE READ readers must also answer
// without waiting for the writer (ALGORITHMS C.4 step 2).
func judgeRead(level string, deleting bool, seen observation) error {
	switch {
	case seen.saw == sawError:
		return fmt.Errorf("reader on %s got %s: %v", seen.role, seen.saw, seen.response.Err())
	case seen.saw == sawMixed:
		return fmt.Errorf("reader on %s saw %s", seen.role, seen.saw)
	case seen.saw == sawNotFound && !deleting:
		return fmt.Errorf("reader on %s got not found for a row that was only updated", seen.role)
	}
	changed := seen.saw == sawNew || seen.saw == sawNotFound
	if changed && seen.beforeCommit && level != readUncommitted {
		return fmt.Errorf("dirty read on %s: saw %s before the writer committed", seen.role, seen.saw)
	}
	if !seen.beforeCommit && (level == readCommitted || level == repeatableRead) {
		return fmt.Errorf("reader on %s waited for the writer, so the old value was not checked", seen.role)
	}
	return nil
}

func (s *session) judgeObservations(held heldWrite, observations []observation) error {
	var failures []error
	for _, seen := range observations {
		s.see(held.label+" reader "+seen.role, seen.response)
		s.rec.Note("%s: reader on %s saw %s%s after %dms, %s", held.label, seen.role, seen.saw,
			seenColumns(seen.response), seen.response.Duration.Milliseconds(), commitPhase(seen))
		failures = append(failures, judgeRead(s.level, held.after == nil, seen))
	}
	return errors.Join(failures...)
}

func commitPhase(seen observation) string {
	if seen.beforeCommit {
		return "while the writer was uncommitted"
	}
	return "once the writer could have committed"
}

func describeColumns(trip harness.Trip) string {
	return fmt.Sprintf("%s location=%d", describeRow(trip), trip.PULocationID)
}

func seenColumns(response harness.Response) string {
	if response.Body.Trip == nil {
		return fmt.Sprintf(" (HTTP %d)", response.StatusCode)
	}
	return " (" + describeColumns(*response.Body.Trip) + ")"
}

// expectOnEveryNode waits for replication, then reads through every node. want is nil
// when every node must answer not found.
func (s *session) expectOnEveryNode(label string, tripID int64, want *harness.Trip) error {
	if err := s.waitOutbox(); err != nil {
		return err
	}
	var failures []error
	for _, role := range harness.Roles {
		response := s.read(role, tripID, 0)
		s.see(label+" "+role, response)
		failures = append(failures, checkFinalRead(label, role, response, want))
	}
	return errors.Join(failures...)
}

func checkFinalRead(label, role string, response harness.Response, want *harness.Trip) error {
	if want == nil && response.StatusCode == http.StatusNotFound {
		return nil
	}
	if want == nil {
		return fmt.Errorf("%s: %s answered %d, want 404", label, role, response.StatusCode)
	}
	if response.Body.Trip == nil || !sameRow(*response.Body.Trip, *want) {
		return fmt.Errorf("%s: %s shows %s, want %s", label, role, seenColumns(response), describeColumns(*want))
	}
	return nil
}
