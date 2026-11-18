###### Setup as of 10-19-26

---

# Algorithms (stubs)

Write these as numbered steps for the report. No source code.

## A. Update and replication algorithm
**Status: not written.** Depends on the update strategy decision in `DESIGN.md` section 2.

1. TODO: client sends an update for trip T to node N.
2. TODO: decide where the write is executed (N or central).
3. TODO: begin a transaction at the chosen isolation level; lock and read T.
4. TODO: apply the change, increment `version`.
5. TODO: insert one `replication_log` row per target node in the same transaction.
6. TODO: commit; answer the client.
7. TODO: sender picks PENDING rows in `log_id` order per target, POSTs `/internal/replicate`.
8. TODO: receiver applies idempotently (skip if local `version` >= incoming), answers 200.
9. TODO: sender marks the row SENT, or increments `attempts` and retries / marks FAILED.

## B. Recovery algorithm
**Status: not written.**

1. TODO: node comes back (`POST /admin/up` or process start).
2. TODO: find what was missed: entries still PENDING/FAILED at peers for this node.
3. TODO: fetch/receive them in `log_id` order.
4. TODO: apply with the same idempotent rule as step A.8.
5. TODO: flush this node's own pending outbox.
6. TODO: resume normal traffic; verify row counts / versions match.

## C. Locking, isolation and deadlock handling
**Status: draft, needs team review.** Based on the H03 isolation experiments (cases named in brackets). Steps marked TBD depend on the update strategy in `DESIGN.md` section 2.

Two strategies are compared. Strategy L runs trip operations at READ COMMITTED and takes explicit row locks. Strategy S runs them at REPEATABLE READ with no explicit locks. Both are implemented, and the default level is chosen from the test results (`DESIGN.md` section 3).

### C.1 Choosing the level and strategy
1. The client sends an isolation level (RU, RC, RR or SER) and an optional hold time.
2. If the request has no level, the node uses its default level. If there is no default either, the node rejects the request as invalid (400) before opening a transaction.
3. If the hold time is outside 0 to 10 seconds, the node rejects the request as invalid.
4. Strategy L means level RC plus the lock steps below. Strategy S means level RR and no lock steps.

### C.2 Running one transaction
1. Begin a transaction on the local database at the chosen level. The level is set before the transaction starts.
2. Run the operation (read, update, insert or delete).
3. If a hold time was given, wait that long before committing, so a second request can collide with the open transaction.
4. Commit.
5. If any step fails, roll back and return the original error. If the rollback also fails, report both.
6. The whole request has a 30 second limit. When it expires, the transaction is cancelled and rolled back.

### C.3 Which locks are used
1. Single-trip operations lock one row, found by `trip_id` through the primary key.
2. Strategy L uses an exclusive row lock (a locking read for update) before changing a row. It never uses a shared lock followed by an update. [lock-experiments_read-committed, Run 2: both sessions took a shared lock, then both updates deadlocked with 1213.]
3. A locking read ignores the snapshot and reads the latest committed row. [lock-experiments_repeatable-read, Run 1: a plain read returned 2 rows, the locking read 3.]
4. Table locks are not used. [lock-experiments_serializable: the table lock blocked an unrelated read for 25.08 s, it ends the open transaction, and a waiter can wait up to a year.] An implicit commit would also split a data change from its outbox rows, which must commit together.
5. Range locks are not needed, because no operation filters by a range. An update of a missing `trip_id` is answered not found without locking anything else.

### C.4 Read path (both strategies)
1. Begin the transaction (C.2) and read the trip with a plain read. No lock is taken at RC or RR.
2. The reader never waits for a writer. At RC it sees the last committed value. At RR it sees the value as of its first read. [dirty-read and non-repeatable-read cases at RC and RR]
3. At RU the plain read can see an uncommitted value that is later rolled back. [dirty-read_read-uncommitted]
4. At SER the same plain read waits for a writer on that row. [dirty-read_serializable: waited until the writer ended.]
5. If the trip does not exist, answer not found.

### C.5 Update path, Strategy L (RC with a row lock)
1. Begin the transaction at RC (C.2).
2. Read the target trip with an exclusive row lock. A concurrent writer waits here.
3. If the trip does not exist, roll back and answer not found.
4. Apply the change and increase `version` by one.
5. Insert the outbox rows for the target nodes in the same transaction (see A.5).
6. Hold if requested, then commit. This releases the lock and the next waiting writer proceeds.
7. The next writer reads the row as committed by this one, so no update is lost.
8. TBD: on a fragment, the update strategy decision says whether steps 2 to 6 run locally or are forwarded to central first.

### C.6 Update path, Strategy S (RR, no explicit lock)
1. Begin the transaction at RR (C.2).
2. Apply the change and increase `version` by one in the same statement. The statement itself takes an exclusive row lock, so a concurrent writer waits for it.
3. Read the row back after the change and build the outbox payload from that read, not from an earlier read. An earlier plain read at RR comes from the snapshot and may be older than the row the update changed.
4. Insert the outbox rows, hold if requested, then commit.
5. If the trip does not exist, the change affects zero rows and the node answers not found.
6. The new value must be computed by the statement from the current row, not by the application from an earlier read. Otherwise this strategy can lose an update (C.7 step 6).

### C.7 Write + write on the same row (both strategies)
1. Transaction 1 holds the row lock and keeps the transaction open.
2. Transaction 2 asks for the same lock and waits. [lock-experiments_read-committed Run 1: waited 31.67 s.]
3. Transaction 1 commits. Transaction 2 gets the lock and applies on top of the committed row.
4. Both changes apply, `version` goes up by two, and the last writer's value wins.
5. If transaction 2 waits past the limit, it ends as a conflict (C.8).
6. Lost update: this is when a later writer overwrites a change it never saw. It does not occur here, because the second writer waits for the lock and then works from the committed row. It would occur if a writer computed its new value from an earlier read and wrote it back without re-reading. [Not tested in H03; to be confirmed by C3.]

### C.8 Detecting and handling conflicts
1. Deadlock: the database picks one transaction as the victim and rolls it back (error 1213). The other proceeds. [lock-experiments_read-committed Run 2]
2. Lock wait timeout: the database gives up on a lock held too long (error 1205). The default is 50 seconds. [None of the H03 runs triggered it, though the dirty-read SER run waited 48.53 s.]
3. The node rolls back the failed transaction, which releases its locks.
4. The node answers the client with a conflict status (409) carrying the error text.
5. The node logs the case, the level and the duration.
6. The node does not retry by itself. The caller retries the whole transaction. [H03 insight: retry the whole transaction after 1205 or 1213.]
7. The test runner counts each 1213 and 1205 per case and per level.

### C.9 Avoiding deadlocks by design
1. A transaction touches one trip, so there is no lock ordering problem within a node.
2. Strategy L takes the exclusive lock first, so it never holds a shared lock and then asks to upgrade.
3. The replication receiver applies one change per transaction and writes no outbox rows, so replication adds no lock cycles and no loops.
4. TBD: if a write needs locks on two nodes (forwarding), always lock central first, then the fragment.

### C.10 Comparing the strategies
1. Run each concurrency case (C1, C2, C3) at RC with Strategy L and at RR with Strategy S, at least 3 times each.
2. For each run, record the values seen, the final value, the version on every node, deadlocks, lock timeouts and duration.
3. After each run, wait for the outbox to empty and check that all nodes converge.
4. Compare anomalies seen, conflict counts, wait times and convergence. Pick the default level from this table.
5. Also run C1 to C3 at RU and SER to document what each level allows and what waiting it causes.
6. For C3, also run a variant where the new value is computed from an earlier read, and record whether either strategy loses an update.

### C.11 Open questions for the team
1. Should the caller retry a deadlock victim, and how many times?
2. The 30 s request limit is shorter than the 50 s database lock wait, so a long wait ends as a cancelled request, not as error 1205. Lower the database lock wait, or record that outcome as it is?
3. Does Strategy S need a locking read for any case? (Only if a result is computed from an earlier read.)