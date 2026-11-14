package sample

import (
	"fmt"
	"strings"
	"time"
)

const (
	TimeLayout       = "2006-01-02 15:04:05"
	TaxiTypeColumn   = 1
	PickupColumn     = 2
	TaxiTypeYellow   = 1
	TaxiTypeGreen    = 2
	pickupColumnName = "pickup_datetime"
)

var Header = []string{
	"trip_id", "taxi_type", pickupColumnName, "pu_location_id", "fare_amount",
}

func CheckHeader(got []string) error {
	if strings.Join(got, ",") != strings.Join(Header, ",") {
		return fmt.Errorf("unexpected CSV header %v, want %v", got, Header)
	}
	return nil
}

func PickupMonth(value string) (int, error) {
	pickup, err := time.Parse(TimeLayout, value)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", pickupColumnName, err)
	}
	return int(pickup.Month()), nil
}
