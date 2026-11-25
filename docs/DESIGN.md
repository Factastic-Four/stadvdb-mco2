###### Setup as of 11-21-26

---

# Design decisions

Each section has a **Status** line. Everything marked OPEN must be settled
before the report is written.

## 1. Fragmentation criterion
- **Status: DECIDED (confirm Exercise 5 wording with Sir Lief).**
- `pickup_month` 1-6 -> Node 2 (`frag2`), 7-12 -> Node 3 (`frag3`).
  Implemented only in `internal/fragment.Owner`.
- Balance: the 300,000-row sample splits 151,234 / 148,766.
- Justification: non-overlapping, complete (union = Central), derived from a
  column that never changes after the trip is created.
- Rule: the pickup month of a trip is never edited (ALGORITHMS.md A.1).

## 2. Update strategy
- **Status: DECIDED.**
- Multi-master (lazy, update anywhere) with row ownership.
- Central holds every row. Node 2 holds months 1 to 6. Node 3 holds months 7
  to 12. Every row has two copies: Central and its owner.
- A node writes the rows it holds and forwards other writes to Central. If
  Central is down, it forwards to the owner of the row.
- Changes replicate through the outbox in both directions after the local
  commit.
- Conflict rule: the higher `version` wins. On a tie with different content,
  Central wins. Each tie is written to the conflict log.
- Why multi-master: the spec asks for replication from Node 2 or 3 to Central
  and from Central to Node 2 or 3. Recovery cases 2 and 4 need both sides to
  accept writes while the other side is down. A single writer would leave
  case 2 with nothing to recover and would stop all writes when Central is
  down.
- Cost: a conflict rule and a conflict log to test (concurrency case 3).
- Details: ALGORITHMS.md section A.

## 3. Isolation level choice
- **Status: OPEN (decide from the test results).**
- One lock method at every level. A write takes an exclusive row lock first
  (`FOR UPDATE`). The level is the only thing that changes between runs.
- The session lock wait is 5 seconds.
- Main test: cases C1, C2 and C3 at 4 levels (RU, RC, RR, SER). That gives 12
  combinations, with at least 3 runs each.
- Lock ablation: a small separate test at RC and RR only. Run the write path
  with and without the lock. In one variant, the node computes the fare from
  its own read, using fare_delta. Record whether an update is lost.
- Choose the default level from the 12-combination results. Weigh anomalies,
  conflicts and throughput. Justify it in the report.
- Details: ALGORITHMS.md section C (C.1, C.2, C.3 and C.13).

## 4. Data transparency
- **Status: DECIDED.**
- Location transparency: a client can ask any node for any trip. A node that
  does not hold the row forwards the request to Central, then to the owner.
- Fragmentation transparency: the client never names a fragment.
- Replication transparency: one write call updates both copies, and the client
  never sees the copies.
- Reads can be old until the outbox is empty (eventual consistency).

## 5. Outbox / delivery semantics
- **Status: DECIDED.**
- Transactional outbox (`replication_log`): the outbox row is written in the
  same transaction as the data change.
- At-least-once delivery. Idempotent apply using `version`.
- One status per row and target: `PENDING` or `SENT`. A row never becomes
  `FAILED`. It stays `PENDING` until the target applies it.
- Per-target ordering by `log_id`. The sender stops at the first failure for a
  target and retries with a delay that grows up to 10 seconds.
- The receiver never writes outbox rows.
- Schema additions needed: a `deleted` column on `trips`, and a
  `conflict_log` table with a unique key on trip ID, version and source node.

## 6. Limitations (required in the report)
- **Status: fill in at the end.** Candidates so far:
  - Fragmentation is by pickup month only. A skewed dataset would split
    unevenly. The pickup month cannot be edited.
  - Central holds a full copy and is the first fallback for every node.
  - The schema is homogeneous. Mixed software is not tested.
  - A higher version wins even if it is not the later write. The node with
    more writes wins. The conflict log records each case.
  - Copies can differ for a short time, until the outbox is empty.
  - The sender stops at the first failed row for a target, so one stuck row
    delays the rest.
  - Locks protect one row at a time. There is no transaction across rows or
    nodes. Only one table is used.
  - If Central times out after receiving a forwarded write, the user must check
    the result before retrying.
  - The outbox grows while a node is down. There is no log truncation and no
    snapshot rebuild.
  - We tested single-node failures. The system recovered from a restart of all
    three nodes (test F9). In that test only the nodes stop. MySQL keeps
    running. We did not cover network partitions.
  - With `hold_ms=10000`, two attempts need 32 s. The 30 s request timeout cuts
    them.
  - A retried insert can leave a gap in the trip IDs. This is harmless.
  - At RU and RC, a row deleted between the two reads of `reads=2` gives 404 for
    the whole request. At RR both reads still show the row. At SER the delete
    waits.
  - A node accepts writes before it catches up after a restart. Such a write
    can lose to a newer change from Central. The conflict log records it only
    when the versions tie. If Central's version is higher, the node's write is
    skipped without a log entry (A.5 step 4).
  - Not a consensus system: no automatic leader election and no partition
    tolerance guarantees.
  - "Node down" is simulated by a flag in the app, while MySQL keeps running.
    A real stop with `CRASH_MODE=docker` is closer but only works for
    containers on the machine that runs the testrunner.
  - Docker on one machine: all three nodes share the CPU, disk and clock, and
    the network between them never fails or slows down. Timings and lock-wait
    results are not representative of three separate machines. This changes if
    the CCS Cloud deployment is completed.
  - `docker-compose.yml` uses dev passwords and no TLS. `CLUSTER_SECRET` is
    one shared secret, sent over plain HTTP and shown in the node's web page.
    It keeps casual calls out of `/admin` and `/internal`, but it is not
    authentication. There is no TLS, no per-node identity and no rate limit.

## 7. ID allocation
- **Status: DECIDED.**
- Each node creates new trip IDs from its own range, so two nodes never create
  the same ID.
- Central starts at 1,000,000,000, Node 2 at 2,000,000,000 and Node 3 at
  3,000,000,000.
- The loaded dataset IDs stay below every range, so they never collide.
- The pickup month, not the ID, decides which node owns a row.

## Open decisions summary
1. Default isolation level (from the test grid)
2. Limitations text (finalize at the end)
3. Fragmentation wording to confirm with sir lief
