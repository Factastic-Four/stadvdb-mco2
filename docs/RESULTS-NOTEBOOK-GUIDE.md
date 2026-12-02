# Results notebook guide

This guide helps you build the results notebook for issue #15. The notebook reads the test results
and draws the tables and charts for the report. You do not need to know how the system works. Read
the sections in order.

## Before you start

You need:

- Python 3 with `pandas`, `matplotlib` and `jupyter`. Install them with
  `pip install pandas matplotlib jupyter`.
- The folder `results/final/` from this repository. It has two sub-folders: `cloud` and `laptop`.

Warning: never edit, move or delete a file in `results/`. The notebook only reads these files.

## What the data is

The team ran a set of tests (cases) on the database. Each case ran 3 times. Each case ran at some
of the 4 isolation levels. An isolation level is a database setting. It decides how much one
transaction can see of another transaction's unfinished work.

We ran the tests in two places:

- **cloud**: the servers in the cloud. It has 48 runs. It has no load runs.
- **laptop**: the servers on a laptop. It has 63 runs, including the load runs.

Each place has one file that you read: `results/final/cloud/all-runs.csv` and
`results/final/laptop/all-runs.csv`. One row in the file is one run of one case.

## Rules from issue #15

1. Label every table and chart "cloud" or "laptop".
2. Do not compare times between cloud and laptop. The machines are different.
3. Show all 3 runs of every case.
4. Take the cloud run number from the file name in `source_file`, not from the JSON.
5. Do not worry about "conflict_log count unavailable" in the cloud F cases. This is expected.

## Case IDs

A case ID is a case name plus a level code. `C2-RC` is case C2 at READ COMMITTED.

| Code | Isolation level |
|---|---|
| RU | READ UNCOMMITTED |
| RC | READ COMMITTED |
| RR | REPEATABLE READ |
| SER | SERIALIZABLE |

| Case | What it tests |
|---|---|
| C1 | Many readers read the same trip at the same time |
| C2 | One writer changes a trip while others read it |
| C2R | One reader reads a trip twice while a writer changes it |
| C3 | Two writers change the same trip |
| V1 | A mixed load: 12 clients for 20 seconds, half reads and half writes. Row lock on |
| V1L | The same load with the row lock off |
| A1, A2 | Two writers change the same trip, with the row lock on and off |
| F1 to F9 | Failure cases: a node stops, then the system must recover |

Cloud has C1, C2, C3 and F1 to F4. Laptop has C2R, V1, V1L, A1, A2 and F5 to F9.

## What the columns mean

You need only these columns.

| Column | Meaning |
|---|---|
| `case_id` | The case and level code, for example `V1-SER` |
| `kind` | `concurrency`, `load`, `ablation` (lock on and off) or `failure` |
| `level` | The isolation level. It is empty for F cases |
| `run` | The run number, 1 to 3 |
| `outcome` | `PASS` or `FAIL`. `PASS` means the system behaved as the case expects |
| `duration_ms` | The time of the whole run in milliseconds. It includes setup and waits |
| `deadlocks` | The number of deadlocks in the run. A deadlock is two transactions that wait on each other. The database cancels one |
| `lock_timeouts` | The number of times a transaction waited too long for a lock |
| `converged` | `true` if all copies of the data matched at the end |
| `tps_total` | Committed reads and writes per second. Load runs only |
| `tps_writes` | Committed writes per second. Load runs only |
| `drain_ms` | The time, after the load stopped, until all changes were copied to the other nodes. Load runs only |
| `pending_at_stop` | The number of changes still waiting to be copied when the load stopped. Load runs only |
| `notes` | A plain-language summary of what happened. Read this first for any run |
| `source_file` | The result file the row came from |

Notes:

- An empty cell means the column does not apply. It does not mean zero.
- `duration_ms` is not a speed score. Many cases pause on purpose.
- `PASS` does not mean no problem happened. A dirty read at READ UNCOMMITTED still passes, because
  that level allows it. A dirty read is reading a change that is not committed yet.

## Important: every run passed

All 111 runs have the outcome `PASS`. A PASS/FAIL table alone shows nothing. The evidence is in
the `notes` column. Show it in the tables.

## Step 1: Load the data

Put this in the first cell.

```python
import pandas as pd
import matplotlib.pyplot as plt

ORDER = ["READ UNCOMMITTED", "READ COMMITTED", "REPEATABLE READ", "SERIALIZABLE"]
BASE = "../results/final"


def load(env):
    frame = pd.read_csv(f"{BASE}/{env}/all-runs.csv")
    frame["env"] = env
    if env == "cloud":
        frame["run"] = frame["source_file"].str.extract(r"-run(\d+)-")[0].astype(int)
    return frame


cloud, laptop = load("cloud"), load("laptop")
```

Change `BASE` if your notebook is in a different folder.

## Step 2: Plot 1, drain_ms per level (laptop)

The load cases V1 and V1L both have `drain_ms`. V1 has 3 runs per level. V1L has 3 more.
Plot V1 first. Add V1L as a second chart if you want to compare the row lock.

```python
loads = laptop[laptop["kind"] == "load"].copy()
loads["mode"] = loads["case_id"].str.extract(r"^(V1L?)-")[0]
v1 = loads[loads["mode"] == "V1"]

drain = v1.groupby("level")["drain_ms"].mean().reindex(ORDER)
ax = drain.plot.bar(rot=15, title="laptop: mean drain_ms per level (V1)")
ax.set_ylabel("drain_ms")
plt.tight_layout()
plt.show()
```

Write one sentence under the chart. State that drain time varies a lot between runs.

## Step 3: Plot 2, tps_total and tps_writes per level (laptop)

```python
tps = v1.groupby("level")[["tps_total", "tps_writes"]].mean().reindex(ORDER)
ax = tps.plot.bar(rot=15, title="laptop: mean TPS per level (V1)")
ax.set_ylabel("committed transactions per second")
plt.tight_layout()
plt.show()
```

Warning: do not say one level is faster than another. TPS varies a lot between runs, and 3 runs
are too few. To show this, add the minimum and maximum of each bar or list all 3 runs in a table.

## Step 4: Table, outcome of every case and run

This is the core table. It shows all 3 runs of every case.

```python
def outcome_table(frame):
    table = frame.pivot_table(index="case_id", columns="run", values="outcome", aggfunc="first")
    table.columns = [f"run {run}" for run in table.columns]
    return table


outcome_table(cloud)
outcome_table(laptop)
```

Show the cloud table and the laptop table separately. Put a heading "cloud" or "laptop" above each.

## Step 5: Table, what each case showed

Because every run passed, add the `notes` text for one run of each case.

```python
def notes_table(frame):
    first = frame[frame["run"] == 1]
    return first[["case_id", "notes"]].set_index("case_id")


pd.set_option("display.max_colwidth", None)
notes_table(laptop)
```

Entries in `notes` are separated by `|`. Read them one by one. Copy the clearest facts into the
report. Examples: "reads differed" at READ COMMITTED and "reads equal" at REPEATABLE READ.

## Step 6: Chart, deadlocks and lock timeouts per level (laptop)

```python
errors = laptop.groupby("level")[["deadlocks", "lock_timeouts"]].sum().reindex(ORDER)
ax = errors.plot.bar(rot=15, title="laptop: total deadlocks and lock timeouts per level")
ax.set_ylabel("count over all runs")
plt.tight_layout()
plt.show()
```

Expected result: SERIALIZABLE has all 1,288 deadlocks. The other 3 levels have 0. If you need a
pie chart, a pie has only one visible slice. A bar chart is clearer.

## Step 7: Lost updates

A lost update is a committed write that is missing from the final row. The count is only in
`notes`, as `lost updates: N of M committed writes`.

```python
lost = laptop[laptop["notes"].fillna("").str.contains("lost updates")].copy()
lost["lost"] = lost["notes"].str.extract(r"lost updates: (\d+) of")[0].astype(int)
lost["writes"] = lost["notes"].str.extract(r"of (\d+) committed")[0].astype(int)
lost[["case_id", "run", "lost", "writes"]]
```

## Step 8: Write the caveats

Put these in a short "Limits" section.

1. Each case has only 3 runs. Do not treat a mean over 3 runs as a firm trend.
2. TPS and drain time vary a lot between runs. Do not rank the levels by them.
3. SERIALIZABLE has slower runs because of its deadlocks. Say this in the report.
4. Cloud and laptop times are not comparable.
5. In C3, one lock timeout per run is on purpose.

## Step 9: The test PDF

The second deliverable is `STADVDB-MCO2-GroupN-Test.pdf`. For each case it needs:

- ID
- purpose
- steps
- expected result
- results of runs 1 to 3
- pass or fail
- log file name

The log file name is the `source_file` value with `.log` instead of `.json`. In the laptop folder,
one file can hold several runs, so several rows can share one log. The purpose, steps
and expected result are in `docs/TEST-PLAN.md`. Build one table from the notebook tables and
that file. Export it to PDF.

## How to know you are done

- The notebook runs from top to bottom with no error.
- Every table says "cloud" or "laptop".
- Every case shows 3 runs.
- `STADVDB-MCO2-GroupN-Test.pdf` exists.
- No file in `results/` changed. Run `git status results/` to check.
