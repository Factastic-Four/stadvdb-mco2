# How to read the results

## Files

| File | One row is | Use it to |
|---|---|---|
| `summary.csv` | one case at one isolation level, over all its runs | compare levels at a glance |
| `all-runs.csv` | one run | check what happened in a single run |

The files in this folder hold the 2026-11-25 set and are no longer rebuilt. For a newer set, run
`python3 -I tools/merge_results.py FOLDER`, for example with `results/final/cloud`. It writes both
files into that folder. Do not edit the CSV files by hand.

## Read this first

- **PASS means the system behaved as that case expects.** It does not mean no anomaly happened.
  For example, a dirty read at READ UNCOMMITTED or a lost update under load can still pass.
- **C3, A1 and A2 have only 1 run here.** The other cases have 3. Do not treat a mean, min or max
  over 1 run as a trend.
- **A lock timeout in C3 is intentional.** One writer is made to wait too long on purpose, so 1 per
  run is expected.
- **Duration is not a speed score for C1, C2, C2R, C3, A1 or A2.** These cases pause transactions on
  purpose to make them overlap.
- **Do not rank isolation levels by TPS.** V1 and V1L vary too much between runs.
- **An empty cell means the column does not apply** to that case. It does not mean zero.

## Cases

| Case | Name | What it does | What to look at |
|---|---|---|---|
| C1 | Concurrent reads | Reads the same trip at the same time, on one node and across nodes | Readers do not block each other |
| C2 | Read + write | A writer updates, then deletes, without committing yet. Every node reads meanwhile | `notes`: did each reader see the old or the new row, and did it wait |
| C2R | Repeatable read | One transaction reads a row twice. A writer changes it in between | `notes`: are the two reads equal, did the writer wait |
| C3 | Write + write | Competing updates, an update beside a delete, updates from two nodes, and one long wait | `final_values`: which write survived |
| V1 | Mixed load, row lock | 12 clients for 20 s on 6 busy trips, half reads and half fare increases | TPS, deadlocks, lag, lost updates in `notes` |
| V1L | Mixed load, no row lock | Same as V1 with the row lock off | Compare with V1 |
| A1 | Two updates, lock on and off | Two writers change different fields of one trip | `notes`: `lost=true` or `false` |
| A2 | Two fare increases, lock on and off | Two writers each add to the same fare | `notes`: `lost=true` or `false` |

A case ID is the case plus a level code. `C2-RC` is case C2 at READ COMMITTED.

| Code | Isolation level |
|---|---|
| RU | READ UNCOMMITTED |
| RC | READ COMMITTED |
| RR | REPEATABLE READ |
| SER | SERIALIZABLE |

## Terms

| Term | Meaning |
|---|---|
| Node | A database server with its API: `central`, `frag2` or `frag3` |
| Central | The node that holds all trips |
| Fragment (`frag2`, `frag3`) | A node that holds only its part of the trips |
| Replication | Copying a committed change to the other node that holds the trip |
| Outbox | The queue of changes still waiting to be copied. `PENDING` means not yet delivered |
| Dirty read | Seeing a change that is not committed yet |
| Non-repeatable read | Reading a row twice in one transaction and getting different values |
| Lost update | A committed write whose effect is missing from the final row |
| Row lock | A lock taken on the row before updating it |
| Deadlock (MySQL 1213) | Two transactions wait on each other, so the database cancels one |
| Lock timeout (MySQL 1205) | A transaction waited too long for a lock and gave up |
| HTTP 404 | Trip not found, for example after a delete |
| HTTP 409 | The API's reply when a transaction hits a conflict such as 1213 or 1205 |

## Columns in `summary.csv`

| Column | Meaning |
|---|---|
| `case` | Case, from the table above |
| `level` | Isolation level |
| `runs` | Number of runs in this row |
| `passes` | Number of runs that passed |
| `duration_s_mean`, `_min`, `_max` | Time of a whole run in seconds, including setup, checks and waiting for replication |
| `tps_mean`, `_min`, `_max` | Committed transactions (reads and writes) per second. V1 and V1L only |
| `deadlocks` | Total over all runs, not an average |
| `lock_timeouts` | Total over all runs, not an average |
| `converged` | `true` only if the copies matched at the end of every run |

The test runner does not retry failed transactions, so every deadlock is counted.

## Columns in `all-runs.csv`

| Column | Meaning |
|---|---|
| `case_id` | Case and level code, such as `V1-SER` |
| `kind` | `concurrency`, `load` or `ablation` (lock on and off) |
| `name` | Short description of the case |
| `level` | Isolation level |
| `run` | Run number within the case |
| `started` | Start time, with time zone |
| `outcome` | `PASS`, `FAIL` or `NOT_IMPLEMENTED` |
| `duration_ms` | Time of the whole run in milliseconds |
| `duration_text` | The same time at full precision |
| `deadlocks` | Deadlocks seen in this run |
| `lock_timeouts` | Lock timeouts seen in this run |
| `converged` | Row counts add up and the checked trips match across nodes |
| `values_seen` | What each request got back |
| `final_values` | Rows at checkpoints and at the end |
| `versions_by_node` | Final version of each test trip, as `node:trip_id=version` |
| `notes` | Plain-language observations. Start here when reading one run |
| `source_file` | File in `results/` the row came from |

### Load columns (V1 and V1L only)

| Column | Meaning |
|---|---|
| `tps_total` | Committed reads and writes per second |
| `tps_writes` | Committed writes per second |
| `reads` | Successful reads |
| `writes` | Committed writes |
| `mysql_1213_errors` | Requests that failed with a deadlock |
| `mysql_1205_errors` | Requests that failed with a lock timeout |
| `http_409_responses` | All conflict replies |
| `other_errors` | Failures that were not conflicts |
| `pending_at_stop` | Changes still in the outbox when the load stopped (replication lag) |
| `drain_ms` | Time from the end of the load until the outbox was empty |

Lost updates have no column of their own. They are in `notes`, as
`lost updates: N of M committed writes`.

## Reading the long text columns

`|` separates entries in `values_seen` and `notes`. `;` separates entries in `final_values` and
`versions_by_node`.

Example from `values_seen`:

`update reader frag2: status=200 version=1 duration=5ms fare=10.00`

The reader on `frag2`, during the update, got a successful reply (200) in 5 ms. It saw version 1
with fare 10.00. A `version` of 0 on a failed or not-found request means no version was returned.

In a spreadsheet, turn on text wrapping or open one cell at a time to read these columns.
