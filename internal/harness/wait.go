package harness

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var ErrTimeout = errors.New("timed out")

func WaitUntil(
	ctx context.Context, condition func() (bool, error), every, timeout time.Duration,
) error {
	if condition == nil || every <= 0 || timeout <= 0 {
		return errors.New("WaitUntil needs a condition, a positive interval and a timeout")
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	var lastErr error
	for {
		done, err := condition()
		if done {
			return nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return timeoutError(timeout, lastErr)
		case <-ticker.C:
		}
	}
}

func timeoutError(timeout time.Duration, lastErr error) error {
	if lastErr == nil {
		return fmt.Errorf("%w after %s: the condition never became true", ErrTimeout, timeout)
	}
	return fmt.Errorf("%w after %s: last problem: %v", ErrTimeout, timeout, lastErr)
}

func OutboxEmpty(ctx context.Context, env Env) (bool, error) {
	for _, role := range Roles {
		nodeURL, err := env.URL(role)
		if err != nil {
			return false, err
		}
		result, response := env.Client.Status(ctx, nodeURL)
		if countUnknown(result, response) {
			return false, unknownCount(role)
		}
		if err := response.Err(); err != nil {
			return false, fmt.Errorf("%s: %w", role, err)
		}
		if !result.Up {
			return false, fmt.Errorf("%s is DOWN", role)
		}
		if result.PendingOutbox > 0 {
			return false, fmt.Errorf("%s has %d pending outbox entries", role, result.PendingOutbox)
		}
	}
	return true, nil
}
