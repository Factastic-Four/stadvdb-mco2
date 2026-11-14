package sample

import "testing"

func TestPickupMonth(t *testing.T) {
	month, err := PickupMonth("2025-07-15 08:30:00")
	if err != nil || month != 7 {
		t.Errorf("got %d, %v; want 7", month, err)
	}
	if _, err := PickupMonth("15/07/2025"); err == nil {
		t.Error("bad format should fail")
	}
}

func TestCheckHeader(t *testing.T) {
	if err := CheckHeader(Header); err != nil {
		t.Error(err)
	}
	if err := CheckHeader([]string{"trip_id"}); err == nil {
		t.Error("short header should fail")
	}
}

func TestHeaderMatchesColumnPositions(t *testing.T) {
	if Header[TaxiTypeColumn] != "taxi_type" || Header[PickupColumn] != "pickup_datetime" {
		t.Errorf("column positions do not match header %v", Header)
	}
}
