###### Setup as of 11-21-26

---
## A. Update and replication algorithm
**Status: qa-pending**

Multi-master with row ownership. Central holds every row. Node 2 holds months
1 to 6. Node 3 holds months 7 to 12. Replication is lazy: a node commits
first, then sends the change to the other side.

### A.1 Rules
1. The owner of a row is Node 2 or Node 3, chosen by the pickup month.
2. Every row has two copies: one on Central and one on its owner.
3. The pickup month of a trip never changes after the trip is created.
4. Each node creates new trip IDs from its own range, so two nodes never
   create the same ID.
5. A delete sets the deleted flag and adds 1 to version. No row is removed.
6. The version starts at 1 and goes up by 1 on every change.
7. The conflict log records every case where two changes have equal versions
   and different content.

### A.2 Where a write runs
1. The user sends a write for trip T to node N.
2. If N holds T, N runs the write locally (A.3). An insert runs on the owner
   of its month, or on Central. For an insert, N holds T if the pickup month
   is in the range of N. Central holds every month.
3. If N does not hold T, N forwards the write to Central with a timeout.
4. If Central is down (the connection fails before the write is sent), N
   forwards the write to the owner of T. If the owner is also down, N rejects
   the write with 503. If Central times out after receiving the write, N
   answers 504 and does not try the owner, because the write may already be
   committed. N does not retry.
5. The node that receives the forwarded write runs it locally (A.3) and
   answers N. N answers the user.

### A.3 Local write transaction
1. Begin a transaction at the chosen isolation level (C.2).
2. Lock T, apply the change and add 1 to version (C.5 or C.6). An insert
   creates the row with version 1.
3. Choose the target. If the node is Central, the target is the owner of T.
   Otherwise, the target is Central.
4. Insert one outbox row with status PENDING. It holds the target, the
   operation, the full new row and the version.
5. Commit and answer the user. The user does not wait for replication.

### A.4 Sender (one per target node)
1. Wake after each commit and every 2 seconds.
2. Read the PENDING rows for this target in log_id order.
3. Send each row to /internal/replicate on the target, with a timeout.
4. On a 200 answer, mark the row SENT and send the next row.
5. On a timeout or an error, add 1 to attempts and keep the row PENDING.
   Stop for this target. Retry after a delay that grows up to 10 seconds.
6. A row never becomes FAILED. It stays PENDING until the target applies it.
7. Two changes to the same row go out in commit order, because the second
   writer waited for the row lock.

### A.5 Receiver and conflict rule
1. Begin a transaction at Read Committed.
2. Lock the local row with the same trip ID. If the row is missing, insert
   the incoming row and go to step 6.
3. If the incoming version is higher than the local version, apply the
   incoming row.
4. If the incoming version is lower, skip it.
5. If the versions are equal and the content is identical, skip it. If the
   content differs, write one row to the conflict log: trip ID, both values,
   both nodes and the winner. The Central version wins. Central skips the
   incoming row. An owner node applies the incoming row. The conflict log has
   a unique key on trip ID, version and source node, so a resent change does
   not add a second row.
6. Commit and answer 200. Also answer 200 for a skip, so the sender marks the
   row SENT.
7. If the transaction fails, roll back and answer 500. The sender retries.
8. The receiver never writes outbox rows. This prevents loops.

### A.6 Convergence and example
1. Each side sends its own change to the other side.
2. After both outboxes are empty, both copies hold the same row: the higher
   version wins, and a tie goes to Central.
3. After each test, wait for the outboxes to empty. Then compare row counts,
   versions and values.

Example:
1. Trip 5 is in March. Node 2 and Central both hold it at version 1, fare 10.
2. A user at Node 2 sets the fare to 20. Node 2 commits version 2 and queues a
   change for Central.
3. At the same time, a user at Central sets the fare to 30. Central commits
   version 2 and queues a change for Node 2.
4. Central receives version 2 with fare 20. The versions tie and the content
   differs, so Central wins. It logs the conflict, skips the change and
   answers 200.
5. Node 2 receives version 2 with fare 30. The versions tie and the content
   differs, so Central wins. Node 2 applies the change.
6. Both nodes hold version 2 with fare 30. The fare 20 is overwritten, and the
   conflict log shows it.

### A.7 Reads and transparency
1. A node answers a read locally if it holds the row. Otherwise, it asks
   Central. If Central does not answer, it asks the owner of the row. If the
   owner does not answer either, it answers 503.
2. The user never chooses a node by month (location transparency).
3. The user sees one table, not three (fragmentation transparency).
4. The user does not see the copies (replication transparency).
5. A local read can be old until the outbox is empty. The system is
   eventually consistent.

### A.8 Failures (details in section B)
1. If a target is down or a write fails, the rows stay PENDING (cases 1, 3).
2. When the target returns, the senders retry in order (cases 2, 4).
3. If Central is down, a node still reads and writes the rows it holds. For
   other rows, it uses the owner of the row (A.2 step 4).

### A.9 Limitations

**DDB design**

1. Fragmentation is by pickup month only. A skewed dataset would split
   unevenly.
2. Central holds a full copy and is the first fallback for every node.
3. The schema is homogeneous. We did not test mixed software.

**Replication, locks and logs**

4. A higher version wins even if it is not the later write. The node with
   more writes wins. The conflict log records each case.
5. Copies can differ for a short time, until the outbox is empty.
6. The sender stops at the first failed row for a target, so one stuck row
   delays the rest.
7. Locks protect one row at a time. There is no transaction across rows or
   nodes.
8. The pickup month cannot be edited.
9. If Central times out after receiving a forwarded write, the user must check
   the result before retrying.

**Recovery**

10. The outbox grows while a node is down. We do not truncate it.
11. We do not rebuild a node from a snapshot. Recovery replays the outbox.
12. We tested single-node failures. Two nodes failing at once is not covered.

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
