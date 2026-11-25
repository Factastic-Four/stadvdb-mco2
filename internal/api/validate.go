package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/sample"
	"stadvdb-mco2/internal/txn"
)

const (
	maxBodyBytes  = 16 << 10
	maxHoldMS     = 10000
	maxLocationID = 32767
)

var (
	errBodyTooLarge = errors.New("request body is too large")
	protectedFields = []string{"trip_id", "pickup_datetime", "pickup_month"}
)

func parseTripID(text string) (int64, error) {
	id, err := strconv.ParseInt(text, 10, 64)
	if err != nil || id < 1 {
		return 0, fmt.Errorf("trip id must be a positive integer, got %q", text)
	}
	return id, nil
}

func parseHold(text string) (time.Duration, error) {
	if text == "" {
		return 0, nil
	}
	millis, err := strconv.Atoi(text)
	if err != nil || millis < 0 || millis > maxHoldMS {
		return 0, fmt.Errorf("hold_ms must be an integer from 0 to %d, got %q", maxHoldMS, text)
	}
	return time.Duration(millis) * time.Millisecond, nil
}

func parseLock(text string) (bool, error) {
	if text == "" {
		return true, nil
	}
	lock, err := strconv.ParseBool(text)
	if err != nil {
		return false, fmt.Errorf("lock must be true or false, got %q", text)
	}
	return lock, nil
}

func parseRetry(text string) (bool, error) {
	if text == "" {
		return true, nil
	}
	retry, err := strconv.ParseBool(text)
	if err != nil {
		return false, fmt.Errorf("retry must be true or false, got %q", text)
	}
	return retry, nil
}

// parseReads is how many times a read looks at the row: 1 (default) or 2.
func parseReads(text string) (int, error) {
	switch text {
	case "", "1":
		return 1, nil
	case "2":
		return 2, nil
	}
	return 0, fmt.Errorf("reads must be 1 or 2, got %q", text)
}

func parseOptions(query url.Values, defaultIsolation string) (txn.Options, error) {
	name := query.Get("isolation")
	if name == "" {
		name = defaultIsolation
	}
	if name == "" {
		return txn.Options{}, errors.New(
			"isolation is required: add ?isolation=RC (or RU, RR, SER) or set DEFAULT_ISOLATION")
	}
	level, err := db.ParseIsolation(name)
	if err != nil {
		return txn.Options{}, err
	}
	hold, err := parseHold(query.Get("hold_ms"))
	if err != nil {
		return txn.Options{}, err
	}
	lock, err := parseLock(query.Get("lock"))
	if err != nil {
		return txn.Options{}, err
	}
	retry, err := parseRetry(query.Get("retry"))
	if err != nil {
		return txn.Options{}, err
	}
	return txn.Options{Level: level, Hold: hold, Lock: lock, RetryDeadlock: retry}, nil
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return nil, errBodyTooLarge
	}
	if err != nil {
		return nil, fmt.Errorf("could not read the request body: %w", err)
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body, nil
}

func decodeStrict(body []byte, target any) error {
	if len(bytes.TrimSpace(body)) == 0 {
		return errors.New("request body is empty")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	if decoder.More() {
		return errors.New("invalid JSON body: more than one JSON value")
	}
	return nil
}

func rejectProtectedFields(body []byte) error {
	return rejectFields(body, protectedFields,
		"cannot be changed: it decides which fragment owns the trip")
}

func rejectFields(body []byte, names []string, reason string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	for _, name := range names {
		if _, found := fields[name]; found {
			return fmt.Errorf("%s %s", name, reason)
		}
	}
	return nil
}

func checkTaxiType(value int) error {
	if value != sample.TaxiTypeYellow && value != sample.TaxiTypeGreen {
		return fmt.Errorf("taxi_type must be 1 (yellow) or 2 (green), got %d", value)
	}
	return nil
}

func checkLocation(value int) error {
	if value < 1 || value > maxLocationID {
		return fmt.Errorf("pu_location_id must be from 1 to %d, got %d", maxLocationID, value)
	}
	return nil
}

func parsePickup(text string) (time.Time, error) {
	pickup, err := time.Parse(sample.TimeLayout, text)
	if err != nil {
		return time.Time{}, fmt.Errorf("pickup_datetime must look like YYYY-MM-DD HH:MM:SS: %w", err)
	}
	return pickup, nil
}

func (req InsertRequest) missingFields() []string {
	checks := []struct {
		name   string
		absent bool
	}{
		{"taxi_type", req.TaxiType == nil},
		{"pickup_datetime", req.PickupDatetime == nil},
		{"pu_location_id", req.PULocationID == nil},
		{"fare_amount", req.FareAmount == nil},
	}
	var missing []string
	for _, check := range checks {
		if check.absent {
			missing = append(missing, check.name)
		}
	}
	return missing
}

func (req InsertRequest) toTrip() (txn.Trip, error) {
	if missing := req.missingFields(); len(missing) > 0 {
		return txn.Trip{}, fmt.Errorf("missing required field(s): %s", strings.Join(missing, ", "))
	}
	pickup, err := parsePickup(*req.PickupDatetime)
	if err != nil {
		return txn.Trip{}, err
	}
	for _, check := range []error{
		checkTaxiType(*req.TaxiType), checkLocation(*req.PULocationID),
		txn.CheckFare(*req.FareAmount),
	} {
		if check != nil {
			return txn.Trip{}, check
		}
	}
	trip := txn.Trip{
		TaxiType:       *req.TaxiType,
		PickupDatetime: pickup,
		PULocationID:   *req.PULocationID,
		FareAmount:     *req.FareAmount,
		PickupMonth:    int(pickup.Month()),
	}
	return trip, nil
}

func (req UpdateRequest) toFields() (txn.UpdateFields, error) {
	if req.FareAmount != nil && req.FareDelta != nil {
		return txn.UpdateFields{}, errors.New("send fare_amount or fare_delta, not both")
	}
	if req.TaxiType == nil && req.PULocationID == nil &&
		req.FareAmount == nil && req.FareDelta == nil {
		return txn.UpdateFields{}, errors.New(
			"nothing to update: send taxi_type, pu_location_id, fare_amount or fare_delta")
	}
	if err := req.check(); err != nil {
		return txn.UpdateFields{}, err
	}
	return txn.UpdateFields{
		TaxiType: req.TaxiType, PULocationID: req.PULocationID,
		FareAmount: req.FareAmount, FareDelta: req.FareDelta,
	}, nil
}

func (req UpdateRequest) check() error {
	if req.TaxiType != nil {
		if err := checkTaxiType(*req.TaxiType); err != nil {
			return err
		}
	}
	if req.PULocationID != nil {
		if err := checkLocation(*req.PULocationID); err != nil {
			return err
		}
	}
	if req.FareAmount != nil {
		return txn.CheckFare(*req.FareAmount)
	}
	return nil
}
