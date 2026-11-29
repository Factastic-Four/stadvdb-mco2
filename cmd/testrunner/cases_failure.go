package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"stadvdb-mco2/internal/config"
	"stadvdb-mco2/internal/db"
	"stadvdb-mco2/internal/envfile"
	"stadvdb-mco2/internal/eventlog"
	"stadvdb-mco2/internal/fragment"
	"stadvdb-mco2/internal/harness"
	"stadvdb-mco2/internal/peer"
	"stadvdb-mco2/internal/replication"
)

const (
	streamPause   = 250 * time.Millisecond
	pendingSettle = 3 * time.Second
	outageFare    = 44.5
	streamFare    = 55.5
	retryAttempts = 2
	f8Month       = 9

	mysqlContainerKey = "CONTAINER_MYSQL_FRAG2"
	outboxQuery       = `SELECT status, attempts, payload FROM replication_log
		WHERE trip_id = ? ORDER BY log_id`
)

type ledgerEntry struct {
	writer string
	trip   harness.Trip
}

type outage struct {
	*session
	down          string
	checkRecovery bool
	ledger        []ledgerEntry
}

func targetOf(writer string, trip harness.Trip) string {
	if writer != config.RoleCentral {
		return config.RoleCentral
	}
	owner, err := fragment.Owner(fragment.Row{PickupMonth: trip.PickupMonth})
	if err != nil {
		return ""
	}
	return owner
}

func (o *outage) log(writer string, trip harness.Trip) {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	o.ledger = append(o.ledger, ledgerEntry{writer, trip})
}

func (o *outage) entries() []ledgerEntry {
	o.mutex.Lock()
	defer o.mutex.Unlock()
	return append([]ledgerEntry{}, o.ledger...)
}

func (o *outage) heldFor(writer string) int {
	count := 0
	for _, entry := range o.entries() {
		if entry.writer == writer && targetOf(writer, entry.trip) == o.down {
			count++
		}
	}
	return count
}

func (o *outage) insertLogged(writer string, month int) (harness.Trip, error) {
	trip, err := o.insert(writer, month)
	if err == nil {
		o.log(writer, trip)
	}
	return trip, err
}

func (o *outage) updateLogged(writer string, id int64, fare float64) error {
	response := o.update(writer, id, 0, fare)
	trip, err := written(fmt.Sprintf("update trip %d on %s", id, writer), response)
	if err == nil {
		o.log(writer, trip)
	}
	return err
}

func streamMonths(role, down string) []int {
	if role != config.RoleCentral {
		return fragment.MonthsOf(role)
	}
	return fragment.MonthsOf(down)
}

func (o *outage) streamOnce(role string, month int) error {
	trip, err := o.insertLogged(role, month)
	if err != nil {
		return err
	}
	return o.updateLogged(role, trip.TripID, streamFare)
}

func (o *outage) stream(role string, stop <-chan struct{}) error {
	months := streamMonths(role, o.down)
	for turn := 0; ; turn++ {
		if err := o.streamOnce(role, months[turn%len(months)]); err != nil {
			return fmt.Errorf("steady stream: %w", err)
		}
		select {
		case <-stop:
			return nil
		case <-o.ctx.Done():
			return o.ctx.Err()
		case <-time.After(streamPause):
		}
	}
}

func (o *outage) upRoles() []string {
	var roles []string
	for _, role := range harness.Roles {
		if role != o.down {
			roles = append(roles, role)
		}
	}
	return roles
}

func (o *outage) startStreams() (finish func() error) {
	stop := make(chan struct{})
	results := make(chan error)
	for _, role := range o.upRoles() {
		go func() { results <- o.stream(role, stop) }()
	}
	return func() error {
		close(stop)
		var failures []error
		for range o.upRoles() {
			failures = append(failures, <-results)
		}
		return errors.Join(failures...)
	}
}

func (o *outage) writeCentralDown(seeds []harness.Trip) error {
	var failures []error
	for index, role := range []string{config.RoleFrag2, config.RoleFrag3} {
		inserted, err := o.insertLogged(role, fragment.MonthsOf(role)[0])
		o.rec.SeeValue(fmt.Sprintf("insert on %s: %s", role, describeRow(inserted)))
		failures = append(failures, err, o.updateLogged(role, seeds[index].TripID, outageFare))
	}
	return errors.Join(failures...)
}

func (o *outage) writeFragmentDown(seeds []harness.Trip) error {
	var failures []error
	for _, month := range fragment.MonthsOf(o.down) {
		inserted, err := o.insertLogged(config.RoleCentral, month)
		o.rec.SeeValue(fmt.Sprintf("insert month %d on central: %s", month, describeRow(inserted)))
		failures = append(failures, err)
	}
	failures = append(failures, o.updateLogged(config.RoleCentral, seeds[0].TripID, outageFare))
	return errors.Join(failures...)
}

func (o *outage) writersToDown() []string {
	if o.down == config.RoleCentral {
		return []string{config.RoleFrag2, config.RoleFrag3}
	}
	return []string{config.RoleCentral}
}

func (o *outage) checkPending() error {
	for _, check := range []string{"first", "after a pause"} {
		for _, writer := range o.writersToDown() {
			held := o.heldFor(writer)
			state, response, err := o.env.KnownStatus(o.ctx, writer)
			if err := errors.Join(err, response.Err()); err != nil {
				return fmt.Errorf("status of %s: %w", writer, err)
			}
			if held == 0 || state.PendingOutbox < int64(held) {
				return fmt.Errorf("%s check: %s wrote %d rows for %s but has %d PENDING",
					check, writer, held, o.down, state.PendingOutbox)
			}
			o.rec.SeeValue(fmt.Sprintf("%s check: %s pending=%d, rows for %s=%d",
				check, writer, state.PendingOutbox, o.down, held))
		}
		select {
		case <-o.ctx.Done():
			return o.ctx.Err()
		case <-time.After(pendingSettle):
		}
	}
	return nil
}

func latest(entries []ledgerEntry) map[int64]ledgerEntry {
	newest := map[int64]ledgerEntry{}
	for _, entry := range entries {
		if entry.trip.Version >= newest[entry.trip.TripID].trip.Version {
			newest[entry.trip.TripID] = entry
		}
	}
	return newest
}

func (o *outage) delivered(during []ledgerEntry) (int, error) {
	var failures []error
	arrived := map[int64]bool{}
	for id, entry := range latest(o.entries()) {
		target := targetOf(entry.writer, entry.trip)
		row, err := o.row(target, id)
		if err == nil && !sameRow(row, entry.trip) {
			err = fmt.Errorf("trip %d on %s is %s, want %s",
				id, target, describeRow(row), describeRow(entry.trip))
		}
		arrived[id] = err == nil
		failures = append(failures, err)
	}
	count := 0
	for _, entry := range during {
		if arrived[entry.trip.TripID] {
			count++
		}
	}
	return count, errors.Join(failures...)
}

func (o *outage) seed(months []int) ([]harness.Trip, error) {
	var seeds []harness.Trip
	for _, month := range months {
		trip, err := o.freshTrip(month)
		if err != nil {
			return nil, err
		}
		seeds = append(seeds, trip)
	}
	return seeds, nil
}

func (o *outage) recover(seeds []harness.Trip, during []ledgerEntry, restored time.Time) error {
	waitErr := o.waitOutbox()
	seconds := time.Since(restored).Seconds()
	count, deliveryErr := o.delivered(during)
	o.rec.Note("rows written during the outage: %d (%d held for %s); rows delivered: %d; "+
		"seconds until the outboxes were empty: %.1f",
		len(during), o.heldIn(during), o.down, count, seconds)
	failures := []error{waitErr, deliveryErr}
	for _, seed := range seeds {
		_, err := o.agreedRow(fmt.Sprintf("trip %d", seed.TripID), seed)
		failures = append(failures, err)
	}
	return errors.Join(append(failures, o.converge())...)
}

func (o *outage) heldIn(entries []ledgerEntry) int {
	count := 0
	for _, entry := range entries {
		if targetOf(entry.writer, entry.trip) == o.down {
			count++
		}
	}
	return count
}

func (o *outage) run(months []int, write func([]harness.Trip) error) error {
	if o.env.Crash == nil {
		return errors.New("no crash controller")
	}
	defer o.bringAllUp()
	seeds, err := o.seed(months)
	if err != nil {
		return err
	}
	if err := o.env.Crash.Down(o.ctx, o.down); err != nil {
		return fmt.Errorf("stop %s: %w", o.down, err)
	}
	finish := o.startStreams()
	writeErr := write(seeds)
	pendingErr := o.checkPending()
	during := o.entries()
	restored := time.Now()
	restartErr := o.env.Crash.Up(o.ctx, o.down)
	streamErr := finish()
	outageErr := errors.Join(writeErr, pendingErr, streamErr)
	if restartErr != nil {
		return errors.Join(outageErr, fmt.Errorf("restart %s: %w", o.down, restartErr))
	}
	recoveryErr := o.recover(seeds, during, restored)
	if o.checkRecovery {
		return errors.Join(outageErr, recoveryErr)
	}
	if recoveryErr != nil {
		o.rec.Note("recovery problem, judged by the paired case: %v", recoveryErr)
	}
	return outageErr
}

func newOutage(
	ctx context.Context, env Env, rec *Recorder, down string, checkRecovery bool,
) *outage {
	return &outage{
		session:       newSession(ctx, env, rec, config.DefaultIsolationName),
		down:          down,
		checkRecovery: checkRecovery,
	}
}

func centralOutage(checkRecovery bool) func(context.Context, Env, *Recorder) error {
	return func(ctx context.Context, env Env, rec *Recorder) error {
		o := newOutage(ctx, env, rec, config.RoleCentral, checkRecovery)
		months := []int{
			fragment.MonthsOf(config.RoleFrag2)[0], fragment.MonthsOf(config.RoleFrag3)[0],
		}
		return o.run(months, o.writeCentralDown)
	}
}

func fragmentOutage(checkRecovery bool) func(context.Context, Env, *Recorder) error {
	return func(ctx context.Context, env Env, rec *Recorder) error {
		o := newOutage(ctx, env, rec, config.RoleFrag2, checkRecovery)
		return o.run(fragment.MonthsOf(config.RoleFrag2)[:1], o.writeFragmentDown)
	}
}

func setting(key string) string {
	return envfile.Lookup(envfile.Settings(), key, "")
}

func openNodeDB(ctx context.Context, role string) (*sql.DB, error) {
	key := strings.ToUpper(role) + "_DSN"
	dsn := setting(key)
	if dsn == "" {
		return nil, fmt.Errorf("set %s to check the database of %s", key, role)
	}
	return db.Open(ctx, dsn)
}

func queryCount(ctx context.Context, role, query string, args ...any) (int, error) {
	database, err := openNodeDB(ctx, role)
	if err != nil {
		return 0, err
	}
	defer database.Close()
	var count int
	err = database.QueryRowContext(ctx, query, args...).Scan(&count)
	return count, err
}

func conflictRows(ctx context.Context) (int, error) {
	return queryCount(ctx, config.RoleCentral, `SELECT COUNT(*) FROM conflict_log`)
}

func conflictRowsFor(ctx context.Context, id int64) (int, error) {
	return queryCount(ctx, config.RoleCentral,
		`SELECT COUNT(*) FROM conflict_log WHERE trip_id = ?`, id)
}

type outboxRow struct {
	status   string
	attempts int
	payload  []byte
}

func outboxOf(ctx context.Context, role string, id int64) ([]outboxRow, error) {
	database, err := openNodeDB(ctx, role)
	if err != nil {
		return nil, err
	}
	defer database.Close()
	result, err := database.QueryContext(ctx, outboxQuery, id)
	if err != nil {
		return nil, err
	}
	defer result.Close()
	var rows []outboxRow
	for result.Next() {
		var row outboxRow
		if err := result.Scan(&row.status, &row.attempts, &row.payload); err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, result.Err()
}

func lastOutbox(ctx context.Context, role string, id int64) (outboxRow, error) {
	rows, err := outboxOf(ctx, role, id)
	if err != nil || len(rows) == 0 {
		return outboxRow{}, errors.Join(err, fmt.Errorf("no outbox row for trip %d on %s", id, role))
	}
	return rows[len(rows)-1], nil
}

func (s *session) expectOutbox(role string, id int64, status string) error {
	row, err := lastOutbox(s.ctx, role, id)
	if err != nil {
		return err
	}
	s.rec.SeeValue(fmt.Sprintf("outbox of %s for trip %d: %s, attempts=%d",
		role, id, row.status, row.attempts))
	if row.status != status {
		return fmt.Errorf("outbox row on %s is %s, want %s", role, row.status, status)
	}
	return nil
}

func (s *session) expectStored(role string, want harness.Trip) error {
	database, err := openNodeDB(s.ctx, role)
	if err != nil {
		return err
	}
	defer database.Close()
	var version int
	var fare float64
	err = database.QueryRowContext(s.ctx,
		`SELECT version, fare_amount FROM trips WHERE trip_id = ?`, want.TripID).
		Scan(&version, &fare)
	if err != nil {
		return fmt.Errorf("trip %d on %s: %w", want.TripID, role, err)
	}
	if version != want.Version || fare != want.FareAmount {
		return fmt.Errorf("trip %d on %s is version=%d fare=%.2f, want %s",
			want.TripID, role, version, fare, describeRow(want))
	}
	return nil
}

func (s *session) writeFare(role string, id int64) (harness.Trip, error) {
	response := s.update(role, id, 0, outageFare)
	s.see("update on "+role, response)
	return written(fmt.Sprintf("update trip %d on %s", id, role), response)
}

func (s *session) crash(role string, down bool) error {
	if s.env.Crash == nil {
		return errors.New("no crash controller")
	}
	change, verb := s.env.Crash.Up, "restart"
	if down {
		change, verb = s.env.Crash.Down, "stop"
	}
	if err := change(s.ctx, role); err != nil {
		return fmt.Errorf("%s %s: %w", verb, role, err)
	}
	return nil
}

func (s *session) waitNode(role string) error {
	return harness.WaitUntil(s.ctx, func() (bool, error) {
		state, response := s.env.Client.Status(s.ctx, s.url(role))
		return response.OK() && state.Up && state.DBOK, response.Err()
	}, waitEvery, waitLimit)
}

func (s *session) delivered(source string, want harness.Trip) error {
	if err := s.waitOutbox(); err != nil {
		return err
	}
	final, err := s.agreedRow(fmt.Sprintf("trip %d", want.TripID), want)
	if err != nil {
		return err
	}
	if !sameRow(final, want) {
		return fmt.Errorf("delivered %s, want %s", describeRow(final), describeRow(want))
	}
	return s.expectOutbox(source, want.TripID, "SENT")
}

func dockerCommand(ctx context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, restoreDeadline)
	defer cancel()
	output, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker %s: %w: %s", strings.Join(args, " "), err,
			strings.TrimSpace(string(output)))
	}
	return nil
}

func (s *session) mysqlToKill() (string, error) {
	if _, docker := s.env.Crash.(harness.Docker); !docker {
		return "", nil
	}
	name := setting(mysqlContainerKey)
	if name == "" {
		return "", fmt.Errorf("docker mode needs %s to hard kill MySQL", mysqlContainerKey)
	}
	return name, nil
}

func (s *session) crashWriter(writer, mysql string, committed time.Time) error {
	if mysql != "" {
		if err := dockerCommand(s.ctx, "kill", mysql); err != nil {
			return err
		}
		s.rec.Note("killed %s %d ms after the commit answer",
			mysql, time.Since(committed).Milliseconds())
	}
	if err := s.crash(writer, true); err != nil {
		return err
	}
	if mysql != "" {
		if err := dockerCommand(s.ctx, "start", mysql); err != nil {
			return err
		}
	}
	if err := s.crash(writer, false); err != nil {
		return err
	}
	return s.waitNode(writer)
}

func stopAfterCommit(s *session) error {
	const writer = config.RoleFrag2
	mysql, err := s.mysqlToKill()
	if err != nil {
		return err
	}
	if mysql != "" {
		defer func() {
			if err := dockerCommand(context.WithoutCancel(s.ctx), "start", mysql); err != nil {
				s.rec.Note("%v", err)
			}
		}()
	} else {
		s.rec.Note("flag mode: the node is flagged down and MySQL keeps running")
	}
	trip, err := s.freshTrip(c3Month)
	if err != nil {
		return err
	}
	if err := s.crash(config.RoleCentral, true); err != nil {
		return err
	}
	want, err := s.writeFare(writer, trip.TripID)
	if err != nil {
		return err
	}
	if err := s.crashWriter(writer, mysql, time.Now()); err != nil {
		return err
	}
	if err := errors.Join(s.expectStored(writer, want),
		s.expectOutbox(writer, trip.TripID, "PENDING")); err != nil {
		return fmt.Errorf("after the restart: %w", err)
	}
	s.rec.Note("after the restart the row and its PENDING outbox row both existed")
	if err := s.crash(config.RoleCentral, false); err != nil {
		return err
	}
	return s.delivered(writer, want)
}

func (s *session) replicate(target string, entry replication.Entry) error {
	client := peer.NewClient(config.Config{
		ClusterSecret: setting("CLUSTER_SECRET"), PeerTimeout: defaultTimeout,
	})
	code, err := client.Send(s.ctx, target, s.url(target), http.MethodPost,
		"/internal/replicate", entry, nil)
	s.rec.SeeValue(fmt.Sprintf("replicate trip %d to %s: status=%d", entry.TripID, target, code))
	if err != nil || code != http.StatusOK {
		return errors.Join(err, fmt.Errorf("replicate answered %d, want 200", code))
	}
	return nil
}

func (s *session) sendTwice(entry replication.Entry, want harness.Trip, conflicts int) error {
	for copyNumber := 1; copyNumber <= 2; copyNumber++ {
		if err := s.replicate(config.RoleCentral, entry); err != nil {
			return fmt.Errorf("copy %d: %w", copyNumber, err)
		}
		count, err := conflictRowsFor(s.ctx, entry.TripID)
		if err != nil {
			return err
		}
		s.rec.Note("copy %d of trip %d: conflict rows=%d (want %d)",
			copyNumber, entry.TripID, count, conflicts)
		if count != conflicts {
			return fmt.Errorf("copy %d left %d conflict rows, want %d", copyNumber, count, conflicts)
		}
		if err := s.expectStored(config.RoleCentral, want); err != nil {
			return fmt.Errorf("copy %d: %w", copyNumber, err)
		}
	}
	return nil
}

func tiedChange(payload []byte) ([]byte, error) {
	var incoming replication.TripPayload
	if err := json.Unmarshal(payload, &incoming); err != nil {
		return nil, err
	}
	incoming.FareAmount++
	return json.Marshal(incoming)
}

func duplicateDelivery(s *session) error {
	trip, err := s.freshTrip(c3Month)
	if err != nil {
		return err
	}
	want, err := s.writeFare(config.RoleFrag2, trip.TripID)
	if err != nil {
		return err
	}
	if err := s.delivered(config.RoleFrag2, want); err != nil {
		return err
	}
	sent, err := lastOutbox(s.ctx, config.RoleFrag2, trip.TripID)
	if err != nil {
		return err
	}
	entry := replication.Entry{
		TripID: trip.TripID, Op: "UPDATE", Payload: sent.payload,
		TargetNode: config.RoleCentral, SourceNode: config.RoleFrag2,
	}
	s.rec.Note("resending the delivered change")
	if err := s.sendTwice(entry, want, 0); err != nil {
		return err
	}
	if entry.Payload, err = tiedChange(sent.payload); err != nil {
		return err
	}
	s.rec.Note("sending a tied change with a different fare")
	return s.sendTwice(entry, want, 1)
}

func (s *session) noteSenderError(source, target string) {
	client := peer.NewClient(config.Config{
		ClusterSecret: setting("CLUSTER_SECRET"), PeerTimeout: defaultTimeout,
	})
	var events []eventlog.Event
	_, err := client.Send(s.ctx, source, s.url(source), http.MethodGet,
		fmt.Sprintf("/internal/events?limit=%d", eventLimit), nil, &events)
	if err != nil {
		s.rec.Note("could not read the events of %s: %v", source, err)
		return
	}
	for _, event := range events {
		if strings.Contains(event.Message, "replication to "+target+" paused") {
			s.rec.Note("%s: %s", source, event.Message)
			return
		}
	}
}

func (s *session) waitRetries(source string, id int64) error {
	return harness.WaitUntil(s.ctx, func() (bool, error) {
		row, err := lastOutbox(s.ctx, source, id)
		if err == nil && row.status != "PENDING" {
			err = fmt.Errorf("the row is %s while the lock is held", row.status)
		}
		return err == nil && row.attempts >= retryAttempts, err
	}, waitEvery, waitLimit)
}

func (s *session) blockedDelivery(source, target string) error {
	trip, err := s.freshTrip(c3Month)
	if err != nil {
		return err
	}
	database, err := openNodeDB(s.ctx, target)
	if err != nil {
		return err
	}
	defer database.Close()
	lock, err := database.BeginTx(s.ctx, nil)
	if err != nil {
		return err
	}
	defer lock.Rollback()
	var version int
	err = lock.QueryRowContext(s.ctx,
		`SELECT version FROM trips WHERE trip_id = ? FOR UPDATE`, trip.TripID).Scan(&version)
	if err != nil {
		return fmt.Errorf("lock trip %d on %s: %w", trip.TripID, target, err)
	}
	want, err := s.writeFare(source, trip.TripID)
	if err != nil {
		return err
	}
	if err := s.waitRetries(source, trip.TripID); err != nil {
		return fmt.Errorf("%s to %s: %w", source, target, err)
	}
	if err := errors.Join(s.expectOutbox(source, trip.TripID, "PENDING"),
		s.expectStored(target, trip)); err != nil {
		return fmt.Errorf("while %s was locked: %w", target, err)
	}
	s.noteSenderError(source, target)
	if err := lock.Rollback(); err != nil {
		return fmt.Errorf("release the lock: %w", err)
	}
	if err := s.delivered(source, want); err != nil {
		return err
	}
	conflicts, err := conflictRowsFor(s.ctx, trip.TripID)
	if err != nil || conflicts != 0 || want.Version != trip.Version+1 {
		return errors.Join(err, fmt.Errorf("trip %d: version %d, %d conflict rows",
			trip.TripID, want.Version, conflicts))
	}
	s.rec.Note("%s to %s: stayed PENDING while locked, applied once after release (version %d)",
		source, target, want.Version)
	return nil
}

func lockedReceiver(s *session) error {
	return errors.Join(
		s.blockedDelivery(config.RoleFrag2, config.RoleCentral),
		s.blockedDelivery(config.RoleCentral, config.RoleFrag2),
	)
}

func forwardedToOwner(s *session) error {
	const via, owner = config.RoleFrag2, config.RoleFrag3
	trip, err := s.freshTrip(f8Month)
	if err != nil {
		return err
	}
	if err := s.crash(config.RoleCentral, true); err != nil {
		return err
	}
	response := s.update(via, trip.TripID, 0, outageFare)
	s.see("update through "+via, response)
	want, err := written(fmt.Sprintf("update trip %d through %s", trip.TripID, via), response)
	if err != nil {
		return err
	}
	if response.Body.Node != owner {
		return fmt.Errorf("the write ran on %q, want %s", response.Body.Node, owner)
	}
	if err := errors.Join(s.expectStored(owner, want),
		s.expectOutbox(owner, trip.TripID, "PENDING")); err != nil {
		return fmt.Errorf("while central was down: %w", err)
	}
	stray, err := outboxOf(s.ctx, via, trip.TripID)
	if err != nil || len(stray) != 0 {
		return errors.Join(err, fmt.Errorf("%s has %d outbox rows, want 0", via, len(stray)))
	}
	s.rec.Note("committed on %s through %s, with its outbox row PENDING", owner, via)
	if err := s.crash(config.RoleCentral, false); err != nil {
		return err
	}
	return s.delivered(owner, want)
}

func singleTrip(run func(*session) error) func(context.Context, Env, *Recorder) error {
	return func(ctx context.Context, env Env, rec *Recorder) error {
		s := newSession(ctx, env, rec, config.DefaultIsolationName)
		defer s.bringAllUp()
		if err := run(s); err != nil {
			return err
		}
		return s.converge()
	}
}

func countingConflicts(
	run func(context.Context, Env, *Recorder) error,
) func(context.Context, Env, *Recorder) error {
	return func(ctx context.Context, env Env, rec *Recorder) error {
		before, beforeErr := conflictRows(ctx)
		err := run(ctx, env, rec)
		after, afterErr := conflictRows(ctx)
		if countErr := errors.Join(beforeErr, afterErr); countErr != nil {
			rec.Note("conflict_log count unavailable: %v", countErr)
		} else {
			rec.Note("conflict_log rows on central: before %d, after %d", before, after)
		}
		return err
	}
}

func failureCase(id string) func(context.Context, Env, *Recorder) error {
	return countingConflicts(map[string]func(context.Context, Env, *Recorder) error{
		"F1": centralOutage(false), "F2": centralOutage(true),
		"F3": fragmentOutage(false), "F4": fragmentOutage(true),
		"F5": singleTrip(stopAfterCommit), "F6": singleTrip(duplicateDelivery),
		"F7": singleTrip(lockedReceiver), "F8": singleTrip(forwardedToOwner),
	}[id])
}
