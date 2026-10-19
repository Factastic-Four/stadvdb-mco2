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
