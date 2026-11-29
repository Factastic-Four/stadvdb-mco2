###### Setup as of 11-22-26

---
## A. Update and replication algorithm
**Status: Complete**

Multi-master with row ownership. Central holds every row. Node 2 holds months
1 to 6. Node 3 holds months 7 to 12. Replication is lazy: a node commits
first, then sends the change to the other side.

### A.1 Rules
1. The owner of a row is Node 2 or Node 3, chosen by the pickup month.
2. Every row has two copies: one on Central and one on its owner.
3. The pickup month of a trip never changes after the trip is created.
4. Each node creates new trip IDs from its own range, so two nodes never
   create the same ID. Central starts at 1,000,000,000, Node 2 at 2,000,000,000
   and Node 3 at 3,000,000,000. The loaded dataset keeps its IDs.
5. A delete sets the deleted flag and adds 1 to version. No row is removed.
6. The version starts at 1 and goes up by 1 on every change.
7. The conflict log on Central records every case where two changes have equal
   versions and different content.

### A.2 Where a write runs
1. The user sends a write for trip T to node N.
2. If N holds T, N runs the write locally (A.3). An insert runs on the owner
   of its month, or on Central. For an insert, N holds T if the pickup month
   is in the range of N. Central holds every month.
3. If N does not hold T, N forwards the write to Central with a timeout. The
   timeout covers the hold time and the lock wait.
4. Central is down if the connection fails before the write is sent, or Central
   answers 503. N then forwards the write to the owner of T. If the owner is
   also down, N rejects the write with 503. The answer timeout is
   `min(peerTimeout + attempts × (hold + reads × lockWait), requestTimeout)`.
   `attempts` is 1 for a read or `retry=false`. Otherwise it is 2. `reads` is 2
   only for a read with `reads=2`. Otherwise it is 1. If Central times out after
   receiving the write, N answers 504. N does not try the owner, because the
   write may already be committed. N does not retry.
5. The node that receives the forwarded write runs it locally (A.3) and
   answers N. N answers the user.

### A.3 Local write transaction
1. Begin a transaction at the chosen isolation level (C.2).
2. Lock T, apply the change and add 1 to version (C.5, C.6 or C.7).
   An insert creates the row with version 1.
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
   versions are equal and the content differs, Central wins.
   - On Central, write one row to the conflict log: trip ID, both values,
     both nodes and the winner. Skip the incoming row and answer 200.
   - On an owner node, apply the incoming row and write no log row. Answer
     200. Central already logged the same conflict.
   - The conflict log has a unique key on trip ID, version and source node.
     A resent change does not add a second row.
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
   conflict log on Central shows it.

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
   more writes wins. The conflict log records only ties. A lower version is
   skipped without a log entry. In the V1 load test, Central lost 32.5% to
   33.5% of committed writes per isolation level with the row lock on, and
   35.4% to 55.6% with it off (3 runs per level,
   `results/final/laptop/all-runs.csv`).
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
12. We tested single-node failures. The system recovered from a restart of all three nodes (test F9). In that test only the nodes stop. MySQL keeps running. We did not cover network partitions.
13. A node accepts writes before it catches up after a restart. Such a write can lose to a newer change from Central. The conflict log records it only when the versions tie. If Central's version is higher, the node's write is skipped without a log entry (A.5 step 4).

**Retries**

14. With `hold_ms=10000`, two attempts need 32 s. The 30 s request timeout cuts them.
15. A retried insert can leave a gap in the trip IDs. This is harmless.

**Reads**

16. At RU and RC, a row deleted between the two reads gives 404 for the whole request. At RR both reads still show the row. At SER the delete waits.

## B. Recovery algorithm
**Status: draft, needs team review.**

A node that comes back does not ask for a copy of the data. Its peers still hold the changes it missed as PENDING outbox rows, and their senders (A.4) deliver them. A row becomes SENT only after the target answers 200, so nothing is lost. The steps are the same on Central, Node 2 and Node 3.

### B.1 Cases
1. Case 1, Node 2 or 3 to Central fails: the node already committed the write (A.3 step 5). The outbox row for Central stays PENDING and the sender retries (A.4 step 5). The user does not notice.
2. Case 2, Central returns after missed writes: Central runs B.2. The senders of Node 2 and Node 3 deliver their PENDING rows to Central in log_id order, and Central applies them with the conflict rule (A.5). Central's own PENDING rows for the nodes resume.
3. Case 3, Central to Node 2 or 3 fails: same as case 1 in the other direction. Central keeps accepting writes, and the row for the node stays PENDING.
4. Case 4, Node 2 or 3 returns after missed writes: the node runs B.2. Central's sender delivers the PENDING rows held for the node, and the node's own sender flushes its PENDING rows for Central.

### B.2 Steps when a node comes back
1. The node starts (`POST /admin/up` or process start). After a simulated crash it clears the down flag. After a real stop, MySQL first finishes its own crash recovery, which restores every committed row and the outbox rows committed with them (A.3 step 5). From this point the node answers reads and writes again. A read can be old until step 3 is done (A.7 step 5).
2. Find what was missed: the peers hold PENDING rows whose target is this node. While the node was down, it answered 503 to `/internal/replicate`, so those rows stayed PENDING. Each peer's sender retries after at most 10 seconds (A.4 step 5) and now succeeds.
3. Receive and apply: each peer delivers its rows in log_id order. The node applies each row with the receiver rule (A.5). A higher version applies, and a lower or identical version is skipped. An equal version with different content goes to the conflict log on Central, and Central wins. The node answers 200 for a skip too, so the sender marks the row SENT.
4. Flush its own outbox: the node's sender delivers its PENDING rows to each target in log_id order, including rows committed before the crash. Rows for a target that is still down stay PENDING.
5. Resume normal traffic: nothing else is needed, because the node already answers requests from step 1.
6. Verify (B.3).

### B.3 Verification
1. Wait until `pending_outbox` is 0 on every node that is up (`/api/status`) at two checks in a row.
2. Check that Central's row count equals the row count of Node 2 plus Node 3 (`go run ./cmd/dev demo` does this).
3. Check that the trips changed during the outage have the same version and values on Central and on their owner (A.6 step 3). `go run ./cmd/dev verify` and `GET /api/verify` run steps 2 and 3, and compare version sums and a checksum.
4. If a check fails, the senders keep running. Wait for the outboxes to empty and check again. A difference that stays is a bug.
5. If Central does not answer, a node does not wait for it (A.8 step 3). Its PENDING rows for Central stay PENDING until Central returns. Node 2 and Node 3 never exchange rows, so there is nothing else to wait for.

### B.4 Tests
Run each test 3 times. Log for each run the rows written during the outage, the rows delivered, the time until the outboxes were empty, the conflict count and pass or fail.

1. Stop Central. Write on Node 2 and Node 3. The writes include at least one insert and one update. Restart Central. All writes must reach Central (cases 1 and 2).
2. Stop Node 2. Write rows of months 1 to 6 on Central. The writes include at least one insert and one update. Restart Node 2. It must receive them (cases 3 and 4).
3. Stop a node right after a write commits. After restart, the row and its outbox row must both exist, and the change must be delivered (A.3). A real stop (`CRASH_MODE=docker`) also tests MySQL's own recovery.
4. Send the same change twice. The second copy must be skipped and answered 200, with no second conflict log row (A.5).
5. Update the same trip on Central and on its owner at the same moment (A.6 example). Both must end with Central's value, with one conflict log row, on Central.
6. Stop the target during delivery and restart it. Delivery must continue with no gaps and no duplicates.
7. Make the receiver's transaction fail while it applies a change, for example by holding a lock on the row (C.2 step 3). The receiver must roll back and answer 500, or the sender's timeout must expire first. In both cases the row stays PENDING and the sender retries. Run it once with Central as the receiver (case 1) and once with a node as the receiver (case 3). After the lock is released, the change must apply once, with no duplicate and no second conflict log row.
8. Create PENDING rows in the outboxes, for example by writing while one node is stopped. Then stop all three nodes. Restart them in a different order in each run (for example Central first, then Central last). All outboxes must empty and all copies must match.
9. Send a steady stream of inserts and updates to all three nodes while one node is stopped and restarted. Writes to the running nodes must succeed. After the restart, the outboxes must empty and B.3 must pass.
10. Stop Central. Write on Node 2 a trip owned by Node 3 (A.2 step 4). The change must commit on Node 3, and its outbox row for Central must stay PENDING. After Central restarts, the change must arrive with the same version and values.

After every test, wait for the outboxes to empty. Then check that Central's row count equals the sum of Node 2 and Node 3, and that versions and values match (B.3).

### B.5 Availability and facilities

Availability during a failure
1. If Central is down, Node 2 and Node 3 still read and write the rows they hold. They send other requests to the owner (A.2 step 4, A.7 step 1).
2. If Node 2 or Node 3 is down, Central still holds every row. Users open another node's web app, and requests for the failed node's rows go to Central (A.2 step 3, A.7 step 1).
3. Writes made during an outage stay in the outbox and reach the other side later.

Facilities for recovery
1. The outbox table keeps every committed change until the target confirms it.
2. The sender retries with a growing delay, up to 10 seconds (A.4 step 5).
3. The receiver applies a change only if it is newer, so a resend is safe (A.5).
4. The conflict log records changes that tie.
5. Each node's status page shows its pending outbox count, and the Cluster page shows it for all three nodes.
6. The convergence check compares row counts, versions and values (B.3).

## C. Locking, isolation and deadlock handling
**Status: draft, needs team review.** Based on the H03 isolation experiments (cases named in brackets). Replication details belong to section A and recovery to section B.

### C.1 Level and lock method
1. The client sends an isolation level (RU, RC, RR or SER) and an optional hold time.
2. If the request has no level, the node uses its default level. If there is none, the node rejects the request as invalid (400) before opening a transaction.
3. If the hold time is outside 0 to 10 seconds, the node rejects the request as invalid.
4. The lock method is the same at every level: a write takes an exclusive row lock first (C.3). The level is the only thing that changes between runs, so a result can be tied to the level.
5. The replication receiver ignores the request level and always runs at RC, with no hold time.

### C.2 Running one transaction
1. Set the session lock wait to 5 seconds, then set the level, then begin the transaction. The level is set before the transaction starts.
2. Run the operation.
3. If a hold time was given, wait that long before committing, so a second request can collide with the open transaction.
4. Commit.
5. If any step fails, roll back and return the original error. If the rollback also fails, report both.
6. The whole request has a 30 second limit. A hold of 8 to 10 seconds is longer than the 5 second lock wait, so a waiting writer ends with error 1205 before the request limit.

### C.3 Which locks are used
1. Single-trip operations lock one row, found by `trip_id` through the primary key.
2. A write reads the target row with an exclusive row lock before changing it. It never takes a shared lock and then updates. [lock-experiments_read-committed Run 2: two shared locks, then two updates, deadlocked with 1213.]
3. A locking read ignores the snapshot and reads the latest committed row. [lock-experiments_repeatable-read Run 1: plain read 2 rows, locking read 3.]
4. Table locks are not used. [lock-experiments_serializable: blocked an unrelated read for 25.08 s, ends the open transaction, waiter can wait up to a year.] The implicit commit would also split a data change from its outbox rows, which must commit together.
5. No operation filters by a range, so range locks are not needed.
6. A lock on a missing `trip_id` takes a gap lock at RR and SER. The node therefore ends the transaction at once on not found (C.5 step 3).

### C.4 Read path
1. Begin the transaction (C.2) and read the trip with a plain read. No lock is taken at RC or RR.
2. A reader does not wait for a writer at RC or RR. At RC it sees the last committed value, at RR the value as of its first read. [dirty-read and non-repeatable-read cases]
3. At RU the read can see an uncommitted value that is later rolled back. [dirty-read_read-uncommitted]
4. At SER the read waits for a writer on that row. [dirty-read_serializable: 48.53 s]
5. A soft-deleted trip is treated as not found.
6. A read with `reads=2` reads the row twice in one transaction, with `hold_ms` between. The C2R cases use it.

### C.5 Update path
1. Begin the transaction (C.2).
2. Read the target trip with an exclusive row lock. A concurrent writer waits here. With lock=false, a fare_delta update uses a plain read. Only the ablation uses this.
3. If the trip does not exist or is soft-deleted, roll back at once, with no hold, and answer not found.
4. Apply the change and increase `version` by one. A fare_delta is added to the fare read in step 2.
5. Insert one outbox row for the target in the same transaction (A.3 steps 3 and 4).
6. Hold if requested, then commit. This releases the lock. A fare_delta update holds after step 2 instead, then commits without a second hold.
7. With the lock on, the next writer reads the row as committed by this one. So no update is lost on this node.

### C.6 Insert path
1. Begin the transaction (C.2).
2. Insert the row with `version` 1 and insert one outbox row for the target in the same transaction (A.3 step 4).
3. If the `trip_id` already exists (data loader only), roll back and answer a conflict (409).
4. Hold if requested, then commit.
5. A node always allocates the `trip_id` from its own range (A.1 rule 4). It rejects a request that carries a `trip_id` with 400. Only the data loader may set IDs.

### C.7 Delete path
1. Delete is a soft delete: the row stays and a deleted flag is set. It follows C.5 exactly, setting the flag in step 4.
2. It replicates as an update, so the version rule in C.10 covers it.
3. Deleting an already deleted trip answers not found.

### C.8 Where a write runs
1. A node writes rows it holds. Central holds every row. A fragment holds the rows of its own months only. The rule is in A.2.
2. A fragment that receives a write for a row it does not hold forwards the request to central before opening any local transaction. It holds no lock while it waits.
3. If central is down (the connection fails before the write is sent), the fragment forwards to the owner of the row instead. If central times out after receiving the write, the fragment answers 504 and does not try the owner (A.2 step 4).
4. The node that receives a forwarded write runs it locally. It takes the lock on its own copy only, so a write never holds locks on two nodes.
5. After commit, the change replicates through the outbox to the other copy (A.3 step 4).

### C.9 Write + write on the same row, same node
1. Transaction 1 holds the row lock and keeps the transaction open.
2. Transaction 2 asks for the same lock and waits. [lock-experiments_read-committed Run 1: 31.67 s]
3. Transaction 1 commits. Transaction 2 gets the lock and applies on top of the committed row.
4. If the hold is shorter than the lock wait, both changes apply, `version` goes up by two, and the last writer's value wins. If the hold is longer, transaction 2 ends with 1205 (step 5).
5. If transaction 2 waits past the 5 second lock wait, it ends with 1205 (C.11).

### C.10 Write + write on the same row, different nodes
1. Every row has two copies: central and its owner. Both can commit a change to the same trip at the same time. The database cannot see this as a conflict, so it is resolved when the changes replicate (A.5).
2. A forwarded write does not remove this case. It runs on central, but the owner can still write the row directly. When central is down, a forwarded write runs on the owner (A.2 step 4) and meets central's changes after central returns.
3. When a change arrives, the receiver compares its `version` with the local one. The higher version wins. On a tie with different content, central wins and the conflict is logged on central.
4. The losing change is discarded, whether it lost on a lower version or on a tie. This is a cross-node lost update and a known limit of this design (A.9 step 4).

### C.11 Detecting and handling conflicts
1. Deadlock: the database rolls back one transaction (error 1213). The other proceeds. [lock-experiments_read-committed Run 2]
2. Lock wait timeout: the database gives up after the 5 second lock wait (error 1205). [Not triggered in H03.]
3. The node rolls back the failed transaction, which releases its locks.
4. The node answers the client with a conflict status (409) carrying the error text, and logs the case, the level and the duration.
5. The web path retries the whole transaction once on 1213 only. The test runner never retries, so it can count every conflict.
   The testrunner sends `retry=false`, so it counts every deadlock.
6. The receiver answers 500 on 1213 and 1205 (A.5 step 7), and the sender retries from the outbox.

### C.12 Avoiding deadlocks by design
1. A transaction touches one trip, so there is no lock ordering problem within a node.
2. A write takes the exclusive lock first, so it never upgrades from shared.
3. The receiver runs at RC, so it takes no gap locks. At RR two receivers could take a gap lock on the same missing row, then both insert and deadlock.
4. A write never holds locks on two nodes (C.8 step 2). The database detects deadlocks only inside one node, so this avoids cycles that would show up only as timeouts.

### C.13 Test plan
1. Run C1, C2 and C3 at all 4 levels with the same lock method (12 combinations), at least 3 runs each.
2. In C2, the reader reads the same row twice, with the hold time between the reads.
3. In C3, run update + update and update + soft delete.
4. For each run, record values seen, final value, version on every node, deadlocks, lock timeouts, duration and transactions committed per second.
5. After each run, wait for the outbox to empty and check that all nodes converge.
6. Run C3 across nodes (central and a fragment on the same trip) and record which write survives.
7. Lock ablation, at RC and RR only. A1 sends two updates to different columns, with and without the lock. A2 sends two fare_delta updates. The node reads the fare, holds, then writes the sum. Record whether an update is lost.
8. Pick the default level from the 12-combination table, weighing anomalies, conflicts and throughput.

### C.14 Open questions
None. The soft-delete migration and the matching changes to `GetTrip`, `ListTrips`, the row count and `Converge` are implementation tasks, not design questions.
