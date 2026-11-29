package harness

import (
	"context"
	"errors"
	"fmt"
	"time"

	"stadvdb-mco2/internal/status"
)

const (
	countRetryEvery = 250 * time.Millisecond
	countWaitLimit  = 60 * time.Second
)

var ErrCountUnknown = errors.New("row count unavailable")

func countUnknown(result status.Status, response Response) bool {
	return response.TimedOut || response.OK() && result.Up && !result.CountKnown()
}

func unknownCount(role string) error {
	return fmt.Errorf("%w on %s", ErrCountUnknown, role)
}

func (e Env) KnownStatus(ctx context.Context, role string) (status.Status, Response, error) {
	var result status.Status
	var response Response
	nodeURL, err := e.URL(role)
	if err != nil {
		return result, response, err
	}
	wait := e.CountWait
	if wait <= 0 {
		wait = countWaitLimit
	}
	err = WaitUntil(ctx, func() (bool, error) {
		result, response = e.Client.Status(ctx, nodeURL)
		return !countUnknown(result, response), nil
	}, countRetryEvery, wait)
	if errors.Is(err, ErrTimeout) {
		err = unknownCount(role)
	}
	return result, response, err
}
