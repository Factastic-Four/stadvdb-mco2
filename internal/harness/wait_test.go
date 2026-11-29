package harness

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWaitUntilReturnsWhenTheConditionBecomesTrue(t *testing.T) {
	polls := 0
	condition := func() (bool, error) {
		polls++
		return polls >= 3, nil
	}
	err := WaitUntil(context.Background(), condition, 5*time.Millisecond, time.Second)
	if err != nil || polls != 3 {
		t.Errorf("got %v after %d polls", err, polls)
	}
}

func TestWaitUntilTimesOutWithAClearError(t *testing.T) {
	condition := func() (bool, error) { return false, errors.New("outbox has 4 entries") }
	started := time.Now()
	err := WaitUntil(context.Background(), condition, 10*time.Millisecond, 80*time.Millisecond)
	if !errors.Is(err, ErrTimeout) || !strings.Contains(err.Error(), "outbox has 4 entries") {
		t.Errorf("got %v", err)
	}
	elapsed := time.Since(started)
	if elapsed < 70*time.Millisecond || elapsed > 400*time.Millisecond {
		t.Errorf("returned after %v", elapsed)
	}
}

func TestWaitUntilTimeoutWithoutAProblemSaysSo(t *testing.T) {
	err := WaitUntil(context.Background(), func() (bool, error) { return false, nil },
		5*time.Millisecond, 30*time.Millisecond)
	if !errors.Is(err, ErrTimeout) || !strings.Contains(err.Error(), "never became true") {
		t.Errorf("got %v", err)
	}
}

func TestWaitUntilKeepsPollingThroughErrors(t *testing.T) {
	polls := 0
	condition := func() (bool, error) {
		polls++
		if polls < 3 {
			return false, errors.New("node still starting")
		}
		return true, nil
	}
	if err := WaitUntil(context.Background(), condition, 5*time.Millisecond, time.Second); err != nil {
		t.Errorf("got %v", err)
	}
}

func TestWaitUntilStopsWhenTheContextIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	never := func() (bool, error) { return false, nil }
	err := WaitUntil(ctx, never, 5*time.Millisecond, 5*time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}

func TestWaitUntilRejectsBadArguments(t *testing.T) {
	ok := func() (bool, error) { return true, nil }
	for name, err := range map[string]error{
		"nil condition": WaitUntil(context.Background(), nil, time.Millisecond, time.Second),
		"zero interval": WaitUntil(context.Background(), ok, 0, time.Second),
		"zero timeout":  WaitUntil(context.Background(), ok, time.Millisecond, 0),
	} {
		if err == nil {
			t.Errorf("%s should be rejected", name)
		}
	}
}

func statusServer(t *testing.T, reply string, code int) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		fmt.Fprint(w, reply)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func outboxEnv(t *testing.T, replies ...string) Env {
	t.Helper()
	urls := make([]string, len(replies))
	for index, reply := range replies {
		urls[index] = statusServer(t, reply, 200)
	}
	return Env{CentralURL: urls[0], Frag2URL: urls[1], Frag3URL: urls[2], Client: newTestClient()}
}

func TestOutboxEmpty(t *testing.T) {
	empty := `{"up":true,"db_ok":true,"pending_outbox":0}`
	busy := `{"up":true,"db_ok":true,"pending_outbox":3}`
	down := `{"up":false}`
	cases := []struct {
		name    string
		replies []string
		want    bool
		problem string
	}{
		{"all empty", []string{empty, empty, empty}, true, ""},
		{"one busy", []string{empty, busy, empty}, false, "frag2 has 3 pending"},
		{"one down", []string{empty, empty, down}, false, "frag3 is DOWN"},
	}
	for _, c := range cases {
		got, err := OutboxEmpty(context.Background(), outboxEnv(t, c.replies...))
		badProblem := c.problem != "" && (err == nil || !strings.Contains(err.Error(), c.problem))
		if got != c.want || badProblem {
			t.Errorf("%s: got %v, %v", c.name, got, err)
		}
	}
}

const healthyReply = `{"up":true,"db_ok":true}`

func TestOutboxEmptyWithAnUnreachableNode(t *testing.T) {
	env := outboxEnv(t, healthyReply, healthyReply, healthyReply)
	closed := httptest.NewServer(http.NotFoundHandler())
	env.Frag3URL = closed.URL
	closed.Close()
	got, err := OutboxEmpty(context.Background(), env)
	if got || err == nil || !strings.Contains(err.Error(), "frag3") {
		t.Errorf("got %v, %v", got, err)
	}
}
