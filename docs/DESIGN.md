###### Setup as of 11-29-26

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
- **Status: DECIDED (READ COMMITTED, issue #14).**

**The default isolation level is READ COMMITTED (RC).** It prevents dirty reads without making readers wait for writers. The stricter levels add guarantees that current requests do not need (REPEATABLE READ) or add waiting and deadlocks (SERIALIZABLE).

### Test results

| Level | Read during an uncommitted write (C2) | Two reads in one transaction (C2R) | Lost updates, row lock on (V1) | Lost updates, row lock off (V1L) | Deadlocks (V1L) |
|---|---|---|---|---|---|
| READ UNCOMMITTED | Saw uncommitted data, no wait | Differed; writer did not wait | 32.5% | 41.6% | 0 |
| READ COMMITTED | Saw the old row, no wait | Differed; writer did not wait | 33.3% | 54.9% | 0 |
| REPEATABLE READ | Saw the old row, no wait | Matched; writer did not wait | 33.5% | 55.6% | 0 |
| SERIALIZABLE | Waited about 2 s, then saw the committed result | Matched; writer waited about 2 s | 32.9% | 35.4% | 1288 |

Each case ran 3 times per level. C2 results describe the readers on central and frag3 (12 reads per level); frag2 read its own copy without waiting. Lost updates are a share of committed writes, pooled over the 3 runs.

### Why READ COMMITTED

- **Reads:** no read saw uncommitted data or waited for a writer.
- **Local writes:** every write locks its row with `FOR UPDATE`. In case A2, two concurrent fare increases lost no update with the lock on (3 of 3 runs) and lost one with it off (3 of 3 runs). REPEATABLE READ gave the same results. In case A1, updates to different columns lost nothing with or without the lock.
- **Repeated reads:** no current request depends on two plain reads of a row matching.
- **Replication:** the receiver runs at RC to avoid gap locks (ALGORITHMS C.12). This is a design argument that the tests do not compare across levels.

### Why not the other levels

- **READ UNCOMMITTED:** readers saw changes before they were committed.
- **REPEATABLE READ:** it keeps repeated reads consistent without delaying the writer, which RC cannot do. Current requests do not need this, and it did not reduce lost updates in V1, V1L or the ablation.
- **SERIALIZABLE:** readers waited in C2 and the writer waited in C2R. V1L had 1288 deadlocks (6.4% of write attempts). It lost fewer updates than RC with the lock off, but normal writes keep the lock on, where the levels performed about the same.

### Write conflicts

In case C3, all four levels passed and converged, with no deadlocks and an intentional lock timeout (3 runs per level, one timeout per run). When central and a fragment updated the same row, central's write survived.

### Limitations

- No level prevents lost updates across nodes. Under V1 load, about 33% of committed writes were lost at every level with the row lock on. The design resolves differing copies by version, and central wins ties (ALGORITHMS C.10). V1 does not isolate how much of the loss comes from this.
- Throughput varied too much between runs to rank the levels.
- Revisit this choice if a transaction is added that must read the same data more than once.

### Sources

Result files in `results/final/`. C2 and C3 come from the cloud pass (commit `3a10dc2`), because
the laptop pass did not run them. The other cases come from the laptop pass (code of commit
`f58f6ce`). `summary.csv` and `all-runs.csv` in each folder summarize them.

- C2: `cloud/C2-*-run*.json` (12 files, one per run)
- C3: `cloud/C3-*-run*.json` (12 files, one per run)
- C2R: `laptop/20261129-133922.json`, `20261129-133935.json`, `20261129-133950.json`,
  `20261129-134004.json`
- A1: `laptop/20261129-133744.json`, `20261129-133813.json`
- A2: `laptop/20261129-133840.json`, `20261129-133901.json`
- V1 and V1L: `laptop/20261129-134021.json` to `20261129-135258.json` (24 files, one per run)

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
- **Status: current.** These limits apply to the system today. Review them
  before the report.
  - Fragmentation is by pickup month only. A skewed dataset would split
    unevenly. The pickup month cannot be edited.
  - Central holds a full copy and is the first fallback for every node.
  - The schema is homogeneous. Mixed software is not tested.
  - A higher version wins even if it is not the later write. The node with
    more writes wins. The conflict log records only ties. A lower version is
    skipped without a log entry.
  - In the V1 load test, Central lost 32.5% to 33.5% of committed writes per
    isolation level with the row lock on, and 35.4% to 55.6% with it off (3
    runs per level, `results/final/laptop/all-runs.csv`).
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
  - Cloud pass: three separate machines on the CCS Cloud (private network,
    separate disks and clocks). Results from this pass reflect real network
    latency between nodes.
  - Laptop pass: all three nodes run in Docker on one machine and share the
    CPU, disk and clock. The network between them never fails or slows down.
    Timings and lock-wait results from this pass are not comparable to the
    cloud pass.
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
1. Limitations text (finalize at the end)
2. Fragmentation wording to confirm with sir lief
