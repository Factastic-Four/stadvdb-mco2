package txn

import (
	"database/sql"
	"time"
)

type Options struct {
	Level sql.IsolationLevel
	Hold  time.Duration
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
}
