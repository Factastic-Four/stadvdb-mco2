package harness

import (
	"context"
	"sync"
	"time"
)

type Outcome struct {
	Response Response
	Err      error
	Started  time.Time
	Duration time.Duration
}

func Concurrent(ctx context.Context, fns ...func(ctx context.Context) Outcome) []Outcome {
	outcomes := make([]Outcome, len(fns))
	start := make(chan struct{})
	var ready, done sync.WaitGroup
	for index, fn := range fns {
		ready.Add(1)
		done.Add(1)
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			outcomes[index] = timed(ctx, fn)
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()
	return outcomes
}

func timed(ctx context.Context, fn func(ctx context.Context) Outcome) Outcome {
	started := time.Now()
	outcome := fn(ctx)
	outcome.Started = started
	outcome.Duration = time.Since(started)
	return outcome
}
