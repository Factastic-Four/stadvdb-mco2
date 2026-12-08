package eventlog

import (
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"
)

const (
	KindTxn      = "TXN"
	KindLock     = "LOCK"
	KindRepl     = "REPL"
	KindRecovery = "RECOVERY"
	KindNode     = "NODE"
	KindError    = "ERROR"
)

var Manila = time.FixedZone("PHT", 8*60*60)

type Event struct {
	Time    time.Time
	Node    string
	Kind    string
	Message string
}

type Log struct {
	mutex  sync.Mutex
	node   string
	events []Event
	next   int
	count  int
}

var defaultLog atomic.Pointer[Log]

func NewLog(node string, size int) (*Log, error) {
	if size < 1 {
		return nil, fmt.Errorf("log size must be at least 1 (got %d)", size)
	}
	return &Log{node: node, events: make([]Event, size)}, nil
}

func SetDefault(l *Log) {
	defaultLog.Store(l)
}

func Default() *Log {
	return defaultLog.Load()
}

func (l *Log) Add(kind, msg string) {
	if l == nil {
		return
	}
	event := Event{Time: time.Now(), Node: l.node, Kind: kind, Message: msg}
	l.store(event)
	log.Printf("%s %s %s", event.Node, event.Kind, event.Message)
}

func (l *Log) Addf(kind, format string, args ...any) {
	l.Add(kind, fmt.Sprintf(format, args...))
}

func (l *Log) store(event Event) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.events[l.next] = event
	l.next = (l.next + 1) % len(l.events)
	if l.count < len(l.events) {
		l.count++
	}
}

func (l *Log) Recent(n int) []Event {
	if l == nil || n < 1 {
		return []Event{}
	}
	l.mutex.Lock()
	defer l.mutex.Unlock()
	limit := min(n, l.count)
	recent := make([]Event, 0, limit)
	for age := 0; age < limit; age++ {
		recent = append(recent, l.events[(l.next-1-age+len(l.events))%len(l.events)])
	}
	return recent
}
