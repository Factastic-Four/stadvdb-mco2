package harness

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestConcurrentReallyOverlaps(t *testing.T) {
	arrivedA, arrivedB := make(chan struct{}), make(chan struct{})
	waitFor := func(mine, theirs chan struct{}) func(context.Context) Outcome {
		return func(ctx context.Context) Outcome {
			close(mine)
			select {
			case <-theirs:
				return Outcome{}
			case <-time.After(2 * time.Second):
				return Outcome{Err: errors.New("the other function never started")}
			}
		}
	}
	outcomes := Concurrent(context.Background(), waitFor(arrivedA, arrivedB),
		waitFor(arrivedB, arrivedA))
	for index, outcome := range outcomes {
		if outcome.Err != nil {
			t.Errorf("function %d ran alone: %v", index, outcome.Err)
		}
	}
}

func TestConcurrentStartsEveryoneTogether(t *testing.T) {
	const workers = 8
	var mutex sync.Mutex
	var starts []time.Time
	fn := func(ctx context.Context) Outcome {
		mutex.Lock()
		starts = append(starts, time.Now())
		mutex.Unlock()
		time.Sleep(30 * time.Millisecond)
		return Outcome{}
	}
	fns := make([]func(context.Context) Outcome, workers)
	for index := range fns {
		fns[index] = fn
	}
	outcomes := Concurrent(context.Background(), fns...)
	earliest, latest := starts[0], starts[0]
	for _, moment := range starts {
		if moment.Before(earliest) {
			earliest = moment
		}
		if moment.After(latest) {
			latest = moment
		}
	}
	if len(outcomes) != workers || latest.Sub(earliest) > 25*time.Millisecond {
		t.Errorf("%d outcomes, start spread %v", len(outcomes), latest.Sub(earliest))
	}
}

func TestConcurrentKeepsOrderAndRecordsDurations(t *testing.T) {
	slow := func(ctx context.Context) Outcome {
		time.Sleep(80 * time.Millisecond)
		return Outcome{Response: Response{StatusCode: 201}}
	}
	fast := func(ctx context.Context) Outcome { return Outcome{Response: Response{StatusCode: 200}} }
	failing := func(ctx context.Context) Outcome { return Outcome{Err: errors.New("boom")} }
	outcomes := Concurrent(context.Background(), slow, fast, failing)
	if outcomes[0].Response.StatusCode != 201 || outcomes[1].Response.StatusCode != 200 ||
		outcomes[2].Err == nil {
		t.Fatalf("results are not in call order: %+v", outcomes)
	}
	if outcomes[0].Duration < 70*time.Millisecond || outcomes[1].Duration > 40*time.Millisecond {
		t.Errorf("durations %v and %v", outcomes[0].Duration, outcomes[1].Duration)
	}
	if outcomes[0].Started.IsZero() {
		t.Error("the start time was not recorded")
	}
}

func TestConcurrentWithNothingToRun(t *testing.T) {
	if got := Concurrent(context.Background()); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}
