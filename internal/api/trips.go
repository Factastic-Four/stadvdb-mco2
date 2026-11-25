package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/txn"
)

type Store interface {
	Read(ctx context.Context, opts txn.Options, tripID int64) (txn.Trip, error)
	ReadTwice(ctx context.Context, opts txn.Options, tripID int64) ([]txn.Trip, error)
	Update(
		ctx context.Context, opts txn.Options, tripID int64, fields txn.UpdateFields,
	) (txn.Trip, error)
	Insert(ctx context.Context, opts txn.Options, trip txn.Trip) (txn.Trip, error)
	Delete(ctx context.Context, opts txn.Options, tripID int64) (int, error)
}

type txnStore struct{ db *sql.DB }

func (s txnStore) Read(ctx context.Context, opts txn.Options, id int64) (txn.Trip, error) {
	return txn.Read(ctx, s.db, opts, id)
}

func (s txnStore) ReadTwice(ctx context.Context, opts txn.Options, id int64) ([]txn.Trip, error) {
	return txn.ReadTwice(ctx, s.db, opts, id)
}

func (s txnStore) Update(
	ctx context.Context, opts txn.Options, id int64, fields txn.UpdateFields,
) (txn.Trip, error) {
	return txn.Update(ctx, s.db, opts, id, fields)
}

func (s txnStore) Insert(ctx context.Context, opts txn.Options, trip txn.Trip) (txn.Trip, error) {
	return txn.Insert(ctx, s.db, opts, trip)
}

func (s txnStore) Delete(ctx context.Context, opts txn.Options, id int64) (int, error) {
	return txn.Delete(ctx, s.db, opts, id)
}

func (s *Server) WithStore(store Store) *Server {
	s.store = store
	return s
}

func mapError(err error) (int, string) {
	switch {
	case errors.Is(err, db.ErrNotFound):
		return http.StatusNotFound, err.Error()
	case errors.Is(err, txn.ErrInvalid):
		return http.StatusBadRequest, err.Error()
	case txn.IsConflict(err), db.IsConflict(err):
		return http.StatusConflict, err.Error()
	case errors.Is(err, db.ErrNodeDown):
		return http.StatusServiceUnavailable, err.Error()
	case errors.Is(err, db.ErrNotImplemented):
		return http.StatusNotImplemented, err.Error()
	}
	return http.StatusInternalServerError, err.Error()
}

// retriesHeader tells the client how many times the write was repeated after a deadlock.
const retriesHeader = "X-Deadlock-Retries"

type tripCall struct {
	name  string
	label string
	opts  txn.Options
}

type tripResult struct {
	trip    *txn.Trip
	version int
	reads   []txn.Trip
}

type tripWork func(ctx context.Context) (tripResult, error)

func (s *Server) prepare(w http.ResponseWriter, r *http.Request, name string) (tripCall, bool) {
	opts, err := parseOptions(r.URL.Query(), s.cfg.DefaultIsolation)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return tripCall{}, false
	}
	opts.LockWait = s.cfg.LockWait
	opts.Role = s.cfg.Role
	opts.Retries = new(int)
	return tripCall{name: name, label: "new", opts: opts}, true
}

func (s *Server) prepareWithID(
	w http.ResponseWriter, r *http.Request, name string,
) (tripCall, int64, bool) {
	call, ok := s.prepare(w, r, name)
	if !ok {
		return call, 0, false
	}
	id, err := parseTripID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return call, 0, false
	}
	call.label = strconv.FormatInt(id, 10)
	return call, id, true
}

func (s *Server) tripRead(w http.ResponseWriter, r *http.Request) {
	call, id, ok := s.prepareWithID(w, r, "read")
	if !ok {
		return
	}
	reads, err := parseReads(r.URL.Query().Get("reads"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.forward(w, r, destination{tripID: id, readOnly: true}) {
		return
	}
	s.run(w, r, call, http.StatusOK, func(ctx context.Context) (tripResult, error) {
		if reads == 2 {
			return s.readTwice(ctx, call.opts, id)
		}
		trip, err := s.store.Read(ctx, call.opts, id)
		return tripResult{trip: &trip, version: trip.Version}, err
	})
}

// readTwice answers with both reads. trip and version carry the second one.
func (s *Server) readTwice(ctx context.Context, opts txn.Options, id int64) (tripResult, error) {
	reads, err := s.store.ReadTwice(ctx, opts, id)
	if err != nil {
		return tripResult{}, err
	}
	last := reads[len(reads)-1]
	return tripResult{trip: &last, version: last.Version, reads: reads}, nil
}

func (s *Server) tripUpdate(w http.ResponseWriter, r *http.Request) {
	call, id, ok := s.prepareWithID(w, r, "update")
	if !ok {
		return
	}
	fields, ok := readUpdateFields(w, r)
	if !ok {
		return
	}
	if s.forward(w, r, destination{tripID: id}) {
		return
	}
	s.run(w, r, call, http.StatusOK, func(ctx context.Context) (tripResult, error) {
		trip, err := s.store.Update(ctx, call.opts, id, fields)
		return tripResult{trip: &trip, version: trip.Version}, err
	})
}

func (s *Server) tripInsert(w http.ResponseWriter, r *http.Request) {
	call, ok := s.prepare(w, r, "insert")
	if !ok {
		return
	}
	newTrip, ok := readInsertTrip(w, r)
	if !ok {
		return
	}
	if s.forward(w, r, destination{month: newTrip.PickupMonth}) {
		return
	}
	s.run(w, r, call, http.StatusCreated, func(ctx context.Context) (tripResult, error) {
		trip, err := s.store.Insert(ctx, call.opts, newTrip)
		return tripResult{trip: &trip, version: trip.Version}, err
	})
}

func (s *Server) tripDelete(w http.ResponseWriter, r *http.Request) {
	call, id, ok := s.prepareWithID(w, r, "delete")
	if !ok {
		return
	}
	if s.forward(w, r, destination{tripID: id}) {
		return
	}
	s.run(w, r, call, http.StatusOK, func(ctx context.Context) (tripResult, error) {
		version, err := s.store.Delete(ctx, call.opts, id)
		return tripResult{version: version}, err
	})
}

func readInsertTrip(w http.ResponseWriter, r *http.Request) (txn.Trip, bool) {
	body, err := readBody(w, r)
	if err != nil {
		writeBodyError(w, err)
		return txn.Trip{}, false
	}
	if err := rejectFields(body, []string{"trip_id"}, "is chosen by the node"); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return txn.Trip{}, false
	}
	var request InsertRequest
	if err := decodeStrict(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return txn.Trip{}, false
	}
	trip, err := request.toTrip()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return txn.Trip{}, false
	}
	return trip, true
}

func readUpdateFields(w http.ResponseWriter, r *http.Request) (txn.UpdateFields, bool) {
	body, err := readBody(w, r)
	if err != nil {
		writeBodyError(w, err)
		return txn.UpdateFields{}, false
	}
	if err := rejectProtectedFields(body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return txn.UpdateFields{}, false
	}
	var request UpdateRequest
	if err := decodeStrict(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return txn.UpdateFields{}, false
	}
	fields, err := request.toFields()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return txn.UpdateFields{}, false
	}
	return fields, true
}

func (s *Server) run(
	w http.ResponseWriter, r *http.Request, call tripCall, success int, work tripWork,
) {
	level := db.IsolationName(call.opts.Level)
	events := eventlog.Default()
	events.Addf(
		eventlog.KindTxn,
		"%s trip %s start isolation=%s hold=%dms",
		call.name, call.label, level, call.opts.Hold.Milliseconds())

	ctx, cancel := context.WithTimeout(r.Context(), s.requestTimeout())
	defer cancel()
	started := time.Now()
	result, err := work(ctx)
	if call.opts.Retries != nil {
		w.Header().Set(retriesHeader, strconv.Itoa(*call.opts.Retries))
	}
	elapsed := time.Since(started)
	status, message := success, "ok"

	if err != nil {
		status, message = mapError(err)
	}

	events.Addf(
		eventlog.KindTxn,
		"%s trip %s end isolation=%s result=%d %s duration=%dms",
		call.name, call.label, level, status, message, elapsed.Milliseconds())

	if err != nil {
		writeError(w, status, message)
		return
	}

	writeJSON(w, status, s.buildResponse(result, level, elapsed))
}

func (s *Server) requestTimeout() time.Duration {
	if s.cfg.RequestTimeout > 0 {
		return s.cfg.RequestTimeout
	}

	return config.DefaultRequestTimeoutSecs * time.Second
}

func (s *Server) buildResponse(result tripResult, level string, elapsed time.Duration) Response {
	response := Response{
		Version:    result.version,
		Node:       s.cfg.NodeID,
		Isolation:  level,
		DurationMS: elapsed.Milliseconds(),
	}

	if result.trip != nil {
		trip := tripToJSON(*result.trip)
		response.Trip = &trip
	}
	for _, read := range result.reads {
		response.Reads = append(response.Reads, tripToJSON(read))
	}

	return response
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, ErrorResponse{Error: message})
}

func writeBodyError(w http.ResponseWriter, err error) {
	if errors.Is(err, errBodyTooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, err.Error())
		return
	}

	writeError(w, http.StatusBadRequest, err.Error())
}
