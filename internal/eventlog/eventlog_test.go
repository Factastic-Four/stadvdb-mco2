package eventlog

import (
	"fmt"
	"io"
	"log"
	"os"
	"sync"
	"testing"
)

func TestMain(m *testing.M) {
	log.SetOutput(io.Discard)
	os.Exit(m.Run())
}

func newTestLog(t *testing.T, size int) *Log {
	t.Helper()
	l, err := NewLog("central", size)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func messages(events []Event) []string {
	out := []string{}
	for _, event := range events {
		out = append(out, event.Message)
	}
	return out
}

func equal(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		if got[index] != want[index] {
			return false
		}
	}
	return true
}

func TestNewLogRejectsSizeBelowOne(t *testing.T) {
	for _, size := range []int{0, -1, -100} {
		if _, err := NewLog("central", size); err == nil {
			t.Errorf("size %d should be rejected", size)
		}
	}
	if _, err := NewLog("central", 1); err != nil {
		t.Errorf("size 1 should be accepted: %v", err)
	}
}

func TestRecentIsNewestFirst(t *testing.T) {
	l := newTestLog(t, 5)
	for _, msg := range []string{"a", "b", "c"} {
		l.Add(KindTxn, msg)
	}
	if got := messages(l.Recent(10)); !equal(got, []string{"c", "b", "a"}) {
		t.Errorf("got %v, want [c b a]", got)
	}
}

func TestRingBufferWrapsAndKeepsTheNewest(t *testing.T) {
	l := newTestLog(t, 3)
	for index := 1; index <= 7; index++ {
		l.Addf(KindRepl, "event %d", index)
	}
	if got := messages(l.Recent(10)); !equal(got, []string{"event 7", "event 6", "event 5"}) {
		t.Errorf("got %v, want the last three newest first", got)
	}
}

func TestRecentWithSmallerOrLargerN(t *testing.T) {
	l := newTestLog(t, 4)
	for _, msg := range []string{"a", "b", "c"} {
		l.Add(KindNode, msg)
	}
	if got := messages(l.Recent(2)); !equal(got, []string{"c", "b"}) {
		t.Errorf("Recent(2) = %v", got)
	}
	if got := len(l.Recent(1000)); got != 3 {
		t.Errorf("Recent(1000) returned %d events, want 3", got)
	}
	if got := len(l.Recent(0)) + len(l.Recent(-1)); got != 0 {
		t.Errorf("Recent with n below 1 returned %d events", got)
	}
}

func TestEmptyLogReturnsEmptyList(t *testing.T) {
	events := newTestLog(t, 3).Recent(50)
	if events == nil || len(events) != 0 {
		t.Errorf("got %v, want an empty non-nil list", events)
	}
}

func TestEventFields(t *testing.T) {
	l := newTestLog(t, 3)
	l.Addf(KindError, "boom %d", 7)
	event := l.Recent(1)[0]
	if event.Node != "central" || event.Kind != KindError || event.Message != "boom 7" {
		t.Errorf("unexpected event %+v", event)
	}
	if event.Time.IsZero() {
		t.Error("event time was not set")
	}
}

func TestNilLogIsSafe(t *testing.T) {
	var l *Log
	l.Add(KindNode, "ignored")
	l.Addf(KindNode, "ignored %d", 1)
	if got := l.Recent(5); len(got) != 0 {
		t.Errorf("nil log returned %v", got)
	}
}

func TestConcurrentAdd(t *testing.T) {
	const writers, perWriter, size = 20, 200, 50
	l := newTestLog(t, size)
	var group sync.WaitGroup
	for writer := 0; writer < writers; writer++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for index := 0; index < perWriter; index++ {
				l.Add(KindTxn, fmt.Sprintf("w%d-%d", writer, index))
				l.Recent(10)
			}
		}()
	}
	group.Wait()
	if got := len(l.Recent(1000)); got != size {
		t.Errorf("got %d events, want %d", got, size)
	}
}

func TestDefaultLog(t *testing.T) {
	SetDefault(nil)
	if Default() != nil {
		t.Error("default should start empty")
	}
	l := newTestLog(t, 2)
	SetDefault(l)
	defer SetDefault(nil)
	if Default() != l {
		t.Error("Default did not return the log that was set")
	}
}
