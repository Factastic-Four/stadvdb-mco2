package txn

import (
	"database/sql"
	"time"
)

const (
	MaxHold         = 10 * time.Second
	DefaultLockWait = 5 * time.Second
)

type Options struct {
	Level    sql.IsolationLevel
	Hold     time.Duration
	Lock     bool
	LockWait time.Duration
	Role     string
	// RetryDeadlock repeats a write once after a deadlock. Reads are never retried.
	RetryDeadlock bool
	// Retries, when not nil, is increased by one for the repeated attempt.
	Retries *int
}

type Trip struct {
	TripID         int64
	TaxiType       int
	PickupDatetime time.Time
	PULocationID   int
	FareAmount     float64
	PickupMonth    int
	Version        int
	UpdatedAt      time.Time
}

type UpdateFields struct {
	TaxiType     *int
	PULocationID *int
	FareAmount   *float64
	FareDelta    *float64
}
