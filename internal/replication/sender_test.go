package replication

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/testdb"
)

const (
	senderBaseTripID int64 = 9_200_000_000
	waitTimeout            = 5 * time.Second
)

var errPeerDown = errors.New("peer down")

type fakePoster struct {
	mutex       sync.Mutex
	delivered   []int64
	failAtLogID int64
	failures    int
}

func (poster *fakePoster) Do(_ context.Context, _, _, _ string, body, _ any) error {
	entry := body.(Entry)
	poster.mutex.Lock()
	defer poster.mutex.Unlock()
	if poster.failures > 0 && (poster.failAtLogID == 0 || entry.LogID == poster.failAtLogID) {
		poster.failures--
		return errPeerDown
	}
	poster.delivered = append(poster.delivered, entry.LogID)
	return nil
}

func (poster *fakePoster) deliveredIDs() []int64 {
	poster.mutex.Lock()
	defer poster.mutex.Unlock()
	return append([]int64(nil), poster.delivered...)
}

type outboxRow struct {
	logID    int64
	status   string
	attempts int
	sent     bool
}

func openOutboxDB(t *testing.T, schema string) *sql.DB {
	t.Helper()
	database := testdb.Open(t, schema)
	clearOutbox := func() { database.Exec(`DELETE FROM replication_log`) }
	clearOutbox()
	t.Cleanup(clearOutbox)
	return database
}

func queueRow(t *testing.T, database *sql.DB, tripID int64, target string) int64 {
	t.Helper()
	result, err := database.Exec(
		`INSERT INTO replication_log (trip_id, op, payload, target_node, status)
		 VALUES (?, 'UPDATE', '{}', ?, 'PENDING')`, tripID, target)
	if err != nil {
		t.Fatal(err)
	}
	logID, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return logID
}

func outboxRowOf(t *testing.T, database *sql.DB, logID int64) outboxRow {
	t.Helper()
	row := outboxRow{logID: logID}
	err := database.QueryRow(
		`SELECT status, attempts, sent_at IS NOT NULL FROM replication_log WHERE log_id = ?`, logID,
	).Scan(&row.status, &row.attempts, &row.sent)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func newTestSender(database *sql.DB, poster PeerPoster, isDown func() bool) *Sender {
	return NewSender(config.Config{Role: config.RoleCentral}, database, poster, isDown, nil)
}

func TestGivenCurrentBackoff_WhenGrowing_ThenItDoublesUpToTheLimit(t *testing.T) {
	limit := 10 * time.Second
	cases := []struct{ current, want time.Duration }{
		{0, time.Second},
		{time.Second, 2 * time.Second},
		{4 * time.Second, 8 * time.Second},
		{8 * time.Second, limit},
		{limit, limit},
	}
	for _, testCase := range cases {
		if got := nextBackoff(testCase.current, limit); got != testCase.want {
			t.Errorf("nextBackoff(%v) = %v, want %v", testCase.current, got, testCase.want)
		}
	}
}

func TestGivenLowLimit_WhenStartingBackoff_ThenItNeverExceedsTheLimit(t *testing.T) {
	if got := nextBackoff(0, 20*time.Millisecond); got != 20*time.Millisecond {
		t.Errorf("got %v, want the limit 20ms", got)
	}
}

func TestGivenNodeRole_WhenListingTargets_ThenCentralFeedsBothFragmentsAndFragmentsFeedCentral(t *testing.T) {
	if got := targetRolesFor(config.RoleCentral); len(got) != 2 || got[0] != config.RoleFrag2 || got[1] != config.RoleFrag3 {
		t.Errorf("central targets %v, want frag2 and frag3", got)
	}
	for _, role := range []string{config.RoleFrag2, config.RoleFrag3} {
		if got := targetRolesFor(role); len(got) != 1 || got[0] != config.RoleCentral {
			t.Errorf("%s targets %v, want only central", role, got)
		}
	}
}

func TestGivenUnknownTarget_WhenFlushing_ThenNothingBlocksOrPanics(t *testing.T) {
	sender := newTestSender(nil, &fakePoster{}, nil)
	sender.FlushTarget("nowhere")
	sender.FlushTarget("")
	sender.Notify()
	sender.FlushAll()
}

func TestGivenPendingRows_WhenFlushing_ThenTheyAreDeliveredInLogOrderAndMarkedSent(t *testing.T) {
	database := openOutboxDB(t, "repl_sender_test")
	first := queueRow(t, database, senderBaseTripID+1, config.RoleFrag2)
	second := queueRow(t, database, senderBaseTripID+1, config.RoleFrag2)
	third := queueRow(t, database, senderBaseTripID+2, config.RoleFrag2)
	poster := &fakePoster{}

	err := newTestSender(database, poster, nil).flushTarget(context.Background(), config.RoleFrag2)

	delivered := poster.deliveredIDs()
	if err != nil || len(delivered) != 3 || delivered[0] != first || delivered[1] != second || delivered[2] != third {
		t.Fatalf("delivered %v with error %v, want %d, %d, %d in order", delivered, err, first, second, third)
	}
	for _, logID := range delivered {
		if row := outboxRowOf(t, database, logID); row.status != "SENT" || !row.sent || row.attempts != 0 {
			t.Errorf("row %+v, want SENT with sent_at set and no retries", row)
		}
	}
}

func TestGivenRowsForTwoTargets_WhenFlushingOne_ThenTheOtherStaysPending(t *testing.T) {
	database := openOutboxDB(t, "repl_sender_test")
	forFrag2 := queueRow(t, database, senderBaseTripID+3, config.RoleFrag2)
	forFrag3 := queueRow(t, database, senderBaseTripID+3, config.RoleFrag3)

	err := newTestSender(database, &fakePoster{}, nil).flushTarget(context.Background(), config.RoleFrag2)

	if row := outboxRowOf(t, database, forFrag2); err != nil || row.status != "SENT" {
		t.Errorf("frag2 row %+v, error %v, want SENT", row, err)
	}
	if row := outboxRowOf(t, database, forFrag3); row.status != "PENDING" {
		t.Errorf("frag3 row %+v, want it untouched", row)
	}
}

func TestGivenSecondDeliveryFails_WhenFlushing_ThenTheFailedAndLaterRowsStayPendingInOrder(t *testing.T) {
	database := openOutboxDB(t, "repl_sender_test")
	first := queueRow(t, database, senderBaseTripID+4, config.RoleFrag2)
	second := queueRow(t, database, senderBaseTripID+4, config.RoleFrag2)
	third := queueRow(t, database, senderBaseTripID+4, config.RoleFrag2)
	poster := &fakePoster{failAtLogID: second, failures: 1}

	err := newTestSender(database, poster, nil).flushTarget(context.Background(), config.RoleFrag2)

	if !errors.Is(err, errPeerDown) {
		t.Fatalf("got error %v, want the peer failure", err)
	}
	if delivered := poster.deliveredIDs(); len(delivered) != 1 || delivered[0] != first {
		t.Errorf("delivered %v, want only %d because the third must not overtake the second", delivered, first)
	}
	if row := outboxRowOf(t, database, first); row.status != "SENT" {
		t.Errorf("first row %+v, want SENT", row)
	}
	if row := outboxRowOf(t, database, second); row.status != "PENDING" || row.attempts != 1 {
		t.Errorf("second row %+v, want PENDING with 1 attempt", row)
	}
	if row := outboxRowOf(t, database, third); row.status != "PENDING" || row.attempts != 0 {
		t.Errorf("third row %+v, want PENDING and untouched", row)
	}
}

func TestGivenNodeIsDown_WhenFlushing_ThenNothingIsSent(t *testing.T) {
	database := openOutboxDB(t, "repl_sender_test")
	logID := queueRow(t, database, senderBaseTripID+5, config.RoleFrag2)
	poster := &fakePoster{}

	err := newTestSender(database, poster, func() bool { return true }).
		flushTarget(context.Background(), config.RoleFrag2)

	if row := outboxRowOf(t, database, logID); err != nil || row.status != "PENDING" || len(poster.deliveredIDs()) != 0 {
		t.Errorf("row %+v, error %v, delivered %v, want nothing sent while down", row, err, poster.deliveredIDs())
	}
}

func TestGivenPeerFailsThenRecovers_WhenRunning_ThenTheRowIsEventuallySentAfterRetries(t *testing.T) {
	database := openOutboxDB(t, "repl_sender_test")
	logID := queueRow(t, database, senderBaseTripID+6, config.RoleFrag2)
	poster := &fakePoster{failures: 2}
	sender := newTestSender(database, poster, nil).WithIntervals(10*time.Millisecond, 20*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() {
		sender.Run(ctx)
		close(finished)
	}()

	deadline := time.Now().Add(waitTimeout)
	for outboxRowOf(t, database, logID).status != "SENT" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-finished

	if row := outboxRowOf(t, database, logID); row.status != "SENT" || row.attempts != 2 {
		t.Errorf("row %+v, want SENT after exactly 2 failed attempts", row)
	}
}
