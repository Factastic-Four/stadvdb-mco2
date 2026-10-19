###### Setup as of 10-19-26

---

# Design decisions

Each section has a **Status** line. Everything marked OPEN must be settled before implementing.

## 1. Fragmentation criterion
- **Status: OPEN (default chosen in code, confirm with team).**
- Default: `pickup_month` 1-6 -> Node 2 (`frag2`), 7-12 -> Node 3 (`frag3`). Implemented only in `internal/fragment.Owner`.
- Questions: is a half-year split balanced enough for our sample? Alternative: `pu_location_id` ranges.
- Justification to write: non-overlapping, complete (union = Node 1), derived from a column that never changes on update.

## 2. Update strategy (master-slave vs multi-master)
- **Status: OPEN.**
- Options: (a) central is master, fragments are replicas; writes on a fragment are forwarded to central first. (b) multi-master: write locally, replicate to the other side; needs conflict resolution (version / updated_at).
- Schema already carries `version` and `updated_at` for either option.
- To decide: who orders concurrent writes, what a fragment write does when central is down (failure cases 1 and 3).

## 3. Isolation level choice
- **Status: OPEN.**
- All four levels are tested. Decide the default level for normal operation and justify it from the test results (anomalies seen per level).

## 4. Data transparency
- **Status: OPEN.**
- Location transparency: can a client ask any node for any trip? Fragment nodes may forward reads for rows they do not own.
- Fragmentation transparency: the client never specifies the fragment. Replication transparency: one write call updates all copies.

## 5. Outbox / delivery semantics
- **Status: OPEN.** Proposed: transactional outbox (`replication_log`), at-least-once delivery, idempotent apply using `version`, per-target ordering by `log_id`.

## 6. Limitations (required in the report)
- **Status: fill in at the end.** Candidates so far:
  - "Node down" is simulated by a flag in the app; MySQL itself keeps running.
  - Fragmentation key is fixed; changing a row's `pickup_month` would move it between fragments (not supported).
  - Only one table; no cross-table transactions.
  - Not a consensus system: no automatic leader election, no partition tolerance guarantees.
  - Results come from a sample (a few hundred thousand rows) on a local setup, not from three physical machines unless noted.
  - `docker-compose.yml` uses dev passwords and no TLS/auth.

## Open decisions summary
1. Fragmentation criterion
2. Update strategy (master-slave vs multi-master) and conflict handling
3. Default isolation level
4. Data transparency scope (forwarding of reads/writes)
5. Outbox delivery semantics and retry/FAILED policy
6. Limitations text
