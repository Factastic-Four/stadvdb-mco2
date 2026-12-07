###### Setup as of 12-03-26

---

# Demo script

Click-by-click steps for the demo. The "Recorded" lines are what the test runner saw in the final
passes on 2026-11-29 (`results/final/`, case IDs given). The test runner used its own trips, values
and hold times, so your numbers will differ. `*` means all four isolation levels.

## 1. Before you start

Pick one option. Both use the same `localhost` URLs, so never run both.

**Laptop (local Docker):**

```bash
go run ./cmd/dev setup     # nodes up, sample loaded (skip if already running)
go run ./cmd/dev demo      # preflight: prints "Demo ready" or what to fix
```

**Cloud (SSH tunnel).** Set up SSH first: [TEAM-ACCESS.md](./TEAM-ACCESS.md).

```bash
docker compose -f deploy/docker-compose.yml stop   # free ports 8081 to 8083
go run ./cmd/dev cloud status                      # expect "up":true three times
go run ./cmd/dev cloud tunnel                      # keep this terminal open
go run ./cmd/dev demo                              # in a second terminal
```

`demo` checks that all three nodes are UP, the database works, the pending outbox is empty, and
that frag2 + frag3 = central. It also prints the URLs.

Open four browser windows side by side:

| Window | URL |
| :----- | :-- |
| A | http://localhost:8081 (central) |
| B | http://localhost:8082 (frag2) |
| C | http://localhost:8083 (frag3) |
| D | http://localhost:8081/cluster |

**Public links (cloud, no tunnel).** Each cloud node also has a public link with the same full UI.
Ask the cluster owner for the three links. Do not commit them: anyone with a link can change data
and crash nodes.

For the projector add `?present=1` to a URL (bigger text). The header button toggles it.

Which fragment owns a trip: look at `pickup_month` in the Trips table. Months 1 to 6 live on
frag2, months 7 to 12 on frag3, and every trip lives on central. Trips 1 to about 150000 are in
the first half of the year.

## 2. How the page works

- **Transaction settings** (top of Trip tools) apply to every button: choose the isolation level
  and a **hold before commit**. The hold keeps a transaction open for 0.5 to 10 seconds so a
  second window can collide with it. A request shows `duration_ms`, so you can see who waited.
- Look up, Edit and Insert show the JSON answer (`trip`, `version`, `node`, `isolation`,
  `duration_ms`) in the Result box. Errors show there too.
- The Trips table refreshes every 3 seconds. A row whose `version` is above 1 is highlighted:
  that is a change, and the same row on another node proves replication.
- The Log panel is this node's events. The Cluster page (window D) merges the events of all
  three nodes, newest first.

## 3. Concurrency cases (isolation levels)

Use the same trip in every step, for example trip 5. Pick the isolation level in both windows
and repeat each case for RU, RC, RR and SER. Reset nothing between runs: versions only go up.

**C1 Concurrent reads.** In A: Look up trip 5, hold 5 s. In B (or A in a second tab): Look up
trip 5 right away.
Recorded (`C1-*`, cloud, 3 of 3): reads returned the committed row and did not block each other.
An immediate read during a held read took 10 to 95 ms.

**C2 Read + write.** In A: Edit trip 5, field `fare_amount`, new value 99, hold 5 s. Within the
five seconds, in a second tab of A: Look up trip 5.

Recorded (`C2-*`, cloud, 3 of 3), reader on central:

| Level | Reader saw | Case |
| :---- | :--------- | :--- |
| READ UNCOMMITTED | the uncommitted change, without waiting | `C2-RU` |
| READ COMMITTED | the old row, without waiting | `C2-RC` |
| REPEATABLE READ | the old row, without waiting | `C2-RR` |
| SERIALIZABLE | waited about 2 s, then saw the committed result | `C2-SER` |

**Read twice around a write.** Use the Run case buttons `C2R-*`.
Recorded (`C2R-*`, laptop, 3 of 3): at RU and RC the two reads differed. At RR and SER they were
equal. The writer waited about 2 s only at SER.

**C3 Write + write.** In A: Edit trip 5, `fare_amount` = 10, hold 5 s. At once in a second tab
of A: Edit trip 5, `fare_amount` = 20.
Recorded (`C3-*`, cloud, 3 of 3): both updates on one node applied, one after the other. Updates
from two nodes converged, and central's write survived. With an 8 s hold the waiting writer got
1205. A 409 answer means MySQL reported a deadlock or lock wait timeout.

After any write, look at the other windows (B, C, central): the row should show the new
`version` within a few seconds, and window D should list the replication events.

## 4. Failure cases (use window D)

On the Cluster page each node card has a **Crash** or **Recover** button. A crashed node answers
503 to everything except its status page, and does not run replication.

**F1 Central fails while replicating from a fragment.**
1. In D: Crash central.
2. In B (frag2): Edit a trip whose `pickup_month` is 1 to 6.
3. Recorded (`F1`, cloud, 3 of 3): frag2 and frag3 kept accepting writes and held 84 to 86 rows
   for central as PENDING. The pending outbox is on the Cluster page.

**F2 Central recovers and applies the missed writes.**
1. In D: Recover central.
2. Recorded (`F2`, cloud, 3 of 3): all 85 to 88 held rows reached central and the outboxes were
   empty in 0.4 to 0.6 s.

**F3 A fragment fails while replicating from central.**
1. In D: Crash frag2.
2. In A (central): Edit a trip with `pickup_month` 1 to 6.
3. Recorded (`F3`, cloud, 3 of 3): central kept accepting writes. It held 48 to 49 rows for frag2
   as PENDING, out of 90 to 92 written.

**F4 The fragment recovers and applies the missed writes.**
1. In D: Recover frag2.
2. Recorded (`F4`, cloud, 3 of 3): all rows were delivered and the outboxes were empty in 0.4 to
   0.7 s.

After each failure case run `go run ./cmd/dev demo` again. It must end with "Demo ready" and
`frag2 + frag3 = central`.

### Real crash on the cloud

The Crash button only sets a flag. These commands run a real `docker stop` and `docker start` on
the node container of `frag2` or `frag3`. Central is refused, because the Cluster page lives there,
unless you add `--allow-central`.
Tell the team first. Add `--dry-run` to print the commands and change nothing.

```bash
go run ./cmd/dev cloud stop-node frag2    # stop, show the restart policy and the other two nodes
go run ./cmd/dev cloud start-node frag2   # start, print the drain time and compare row counts
go run ./cmd/dev cloud real-demo frag2    # stop, one update on central, wait for Enter, start
go run ./cmd/dev cloud real-demo central --allow-central    # same, but the update is on frag2
```

- `real-demo` changes `fare_amount` (+1) of trip 5 at READ COMMITTED. Choose another trip with
  `--trip ID`. `frag2` needs `pickup_month` 1 to 6, `frag3` needs 7 to 12, so `frag3` always needs
  `--trip`.
- With `central`, the trip must be owned by `frag2`. The command prints the pending outbox of
  `frag2` before and after the update. The Cluster page is down until central starts again.
- A stopped node stays stopped until you start it. If `real-demo` is interrupted, run
  `start-node` (for central: `start-node central --allow-central`).
- `start-node` and `real-demo` open their own SSH tunnel on ports 18081 to 18083.

## 5. Between runs

- Different trip ids give clean `version` numbers. Use a fresh trip for each case.
- Full reset, laptop (about 2 minutes): `docker compose -f deploy/docker-compose.yml down -v`,
  then `go run ./cmd/dev setup`.
- Full reset, cloud: `go run ./cmd/dev cloud reset`. **DANGEROUS: deletes all data on all three
  machines.** Ask the cluster owner first.

## 6. If something looks wrong

| Symptom | Check |
| :------ | :---- |
| Buttons answer "Choose an isolation level first." | pick a level in Transaction settings |
| 401 on Crash or Recover | the three nodes need the same `CLUSTER_SECRET` |
| A card says `unreachable` | that container or machine is down: `docker compose ps` |
| Numbers differ between nodes | wait for the pending outbox to reach 0, then run `demo` |
