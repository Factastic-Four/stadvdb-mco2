package api

import (
	"stadvdb-mco2/internal/sample"
	"stadvdb-mco2/internal/txn"
)

const timestampLayout = "2006-01-02 15:04:05.000000"

type InsertRequest struct {
	TaxiType       *int     `json:"taxi_type"`
	PickupDatetime *string  `json:"pickup_datetime"`
	PULocationID   *int     `json:"pu_location_id"`
	FareAmount     *float64 `json:"fare_amount"`
}

type UpdateRequest struct {
	TaxiType     *int     `json:"taxi_type"`
	PULocationID *int     `json:"pu_location_id"`
	FareAmount   *float64 `json:"fare_amount"`
	FareDelta    *float64 `json:"fare_delta"`
}

type TripJSON struct {
	TripID         int64   `json:"trip_id"`
	TaxiType       int     `json:"taxi_type"`
	PickupDatetime string  `json:"pickup_datetime"`
	PULocationID   int     `json:"pu_location_id"`
	FareAmount     float64 `json:"fare_amount"`
	PickupMonth    int     `json:"pickup_month"`
	Version        int     `json:"version"`
	UpdatedAt      string  `json:"updated_at"`
}

type Response struct {
	Trip       *TripJSON  `json:"trip,omitempty"`
	Reads      []TripJSON `json:"reads,omitempty"`
	Version    int        `json:"version"`
	Node       string     `json:"node"`
	Isolation  string     `json:"isolation"`
	DurationMS int64      `json:"duration_ms"`
}

type ErrorResponse struct {
	Error string `json:"error"`
}

func tripToJSON(trip txn.Trip) TripJSON {
	return TripJSON{
		TripID:         trip.TripID,
		TaxiType:       trip.TaxiType,
		PickupDatetime: trip.PickupDatetime.Format(sample.TimeLayout),
		PULocationID:   trip.PULocationID,
		FareAmount:     trip.FareAmount,
		PickupMonth:    trip.PickupMonth,
		Version:        trip.Version,
		UpdatedAt:      trip.UpdatedAt.Format(timestampLayout),
	}
}
