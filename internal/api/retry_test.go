package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/txn"
)

// deadlockingStore fails the first deadlocks attempts of an update, through the same
// retry function the real transaction uses.
type deadlockingStore struct {
	Store
	deadlocks int
	attempts  int
}

func (store *deadlockingStore) Update(
	_ context.Context, opts txn.Options, tripID int64, _ txn.UpdateFields,
) (txn.Trip, error) {
	err := txn.RetryOnDeadlock(opts, func() error {
		store.attempts++
		if store.attempts <= store.deadlocks {
			return &mysql.MySQLError{Number: 1213, Message: "Deadlock found"}
		}
		return nil
	}, func() {})
	if err != nil {
		return txn.Trip{}, fmt.Errorf("%w: %w", txn.ErrDeadlock, err)
	}
	return txn.Trip{TripID: tripID, Version: 2}, nil
}

func updateThrough(t *testing.T, store Store, query string) *httptest.ResponseRecorder {
	t.Helper()
	s := newPagesAPI(t, config.Config{DefaultIsolation: "RC"}, &fakeLister{}, nil).WithStore(store)
	return send(s.Handler(), "POST", "/api/trips/42/update"+query, `{"fare_amount":1}`)
}

func TestGivenDeadlocks_WhenUpdatingThroughTheAPI_ThenStatusAndRetryHeaderFollowTheRule(t *testing.T) {
	cases := []struct {
		name         string
		query        string
		deadlocks    int
		wantStatus   int
		wantHeader   string
		wantAttempts int
	}{
		{"no deadlock", "", 0, http.StatusOK, "0", 1},
		{"deadlock then success", "", 1, http.StatusOK, "1", 2},
		{"two deadlocks", "", 2, http.StatusConflict, "1", 2},
		{"retry=false answers at once", "?retry=false", 1, http.StatusConflict, "0", 1},
		{"retry=true is the default", "?retry=true", 1, http.StatusOK, "1", 2},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			store := &deadlockingStore{deadlocks: testCase.deadlocks}

			rec := updateThrough(t, store, testCase.query)

			header := rec.Header().Get(retriesHeader)
			if rec.Code != testCase.wantStatus || header != testCase.wantHeader || store.attempts != testCase.wantAttempts {
				t.Errorf("got %d, header %q, %d attempts; want %d, %q, %d",
					rec.Code, header, store.attempts, testCase.wantStatus, testCase.wantHeader, testCase.wantAttempts)
			}
		})
	}
}

func TestGivenABadRetryValue_WhenUpdating_ThenBadRequestAndNothingRuns(t *testing.T) {
	store := &deadlockingStore{}
	rec := updateThrough(t, store, "?retry=maybe")
	if rec.Code != http.StatusBadRequest || store.attempts != 0 {
		t.Errorf("got %d after %d attempts, want 400 and none", rec.Code, store.attempts)
	}
}

func TestGivenHoldAndLockWait_WhenComputingTheAnswerTimeout_ThenWritesCountTwoAttempts(t *testing.T) {
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, nil)
	s.cfg = config.Config{PeerTimeout: 2 * time.Second, LockWait: 5 * time.Second, RequestTimeout: 30 * time.Second}
	cases := []struct {
		name   string
		target string
		want   time.Duration
	}{
		{"write with retry", "/api/trips/1/update?hold_ms=3000", 18 * time.Second},
		{"write without retry", "/api/trips/1/update?hold_ms=3000&retry=false", 10 * time.Second},
		{"read is never retried", "/api/trips/1/read?hold_ms=3000", 10 * time.Second},
		{"insert with retry", "/api/trips?hold_ms=0", 12 * time.Second},
		{"capped by the request timeout", "/api/trips/1/delete?hold_ms=10000", 30 * time.Second},
		{"two reads count two lock waits", "/api/trips/1/read?hold_ms=3000&reads=2", 15 * time.Second},
		{"reads=1 is a single read", "/api/trips/1/read?hold_ms=3000&reads=1", 10 * time.Second},
		{"the longest double read still fits", "/api/trips/1/read?hold_ms=10000&reads=2", 22 * time.Second},
		{"reads is ignored on a write", "/api/trips/1/update?hold_ms=3000&reads=2", 18 * time.Second},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := s.answerTimeout(httptest.NewRequest("POST", testCase.target, nil)); got != testCase.want {
				t.Errorf("got %v, want %v", got, testCase.want)
			}
		})
	}
}

func TestGivenAForwardedWrite_WhenTheOwnerRetried_ThenTheHeaderIsPassedBack(t *testing.T) {
	central := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("retry") != "false" {
			t.Errorf("the opt-out was not forwarded: %s", r.URL.RawQuery)
		}
		w.Header().Set(retriesHeader, "1")
		writeJSON(w, http.StatusOK, map[string]int{"version": 2})
	}))
	defer central.Close()
	s := newPagesAPI(t, config.Config{}, &fakeLister{}, nil)
	s.cfg = config.Config{Role: config.RoleFrag2, PeerCentralURL: central.URL, DefaultIsolation: "RC"}

	rec := send(s.Handler(), "POST", "/api/trips/42/update?retry=false", `{"fare_amount":1}`)

	if rec.Code != http.StatusOK || rec.Header().Get(retriesHeader) != "1" {
		t.Errorf("got %d with header %q, want 200 and 1", rec.Code, rec.Header().Get(retriesHeader))
	}
}
