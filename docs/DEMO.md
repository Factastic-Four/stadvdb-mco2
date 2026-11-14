###### Setup as of 11-14-26

---

# Demo script

Click-by-click steps for the demo. The "Expected" lines are the textbook behavior of MySQL/InnoDB
and of the design in `DESIGN.md`. Replace them with what your own recorded runs show once the
transaction and replication code exists.

## 1. Before you start

```bash
go run ./cmd/dev setup     # nodes up, sample loaded (skip if already running)
go run ./cmd/dev demo      # preflight: prints "Demo ready" or what to fix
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
Expected: both answer with the same row and version. The second read is not blocked
(`duration_ms` is small) at any level.

**C2 Read + write.** In A: Edit trip 5, field `fare_amount`, new value 99, hold 5 s. Within the
five seconds, in a second tab of A: Look up trip 5.

| Level | Expected for the reader |
| :---- | :---------------------- |
| READ UNCOMMITTED | sees fare 99 at once (dirty read), before the writer commits |
| READ COMMITTED | sees the old fare at once, the new fare only after the commit |
| REPEATABLE READ | sees the old fare at once (snapshot) |
| SERIALIZABLE | waits for the writer: `duration_ms` is close to the remaining hold |

Non-repeatable reads and phantoms need two reads inside one transaction. The "Run case" buttons
are for that (they are wired in a later phase).

**C3 Write + write.** In A: Edit trip 5, `fare_amount` = 10, hold 5 s. At once in a second tab
of A: Edit trip 5, `fare_amount` = 20.
Expected: the second write waits for the first (`duration_ms` is close to the hold), then both
apply, so `version` goes up by 2 and the last writer's value wins. A 409 answer means MySQL
reported a deadlock or lock wait timeout.

After any write, look at the other windows (B, C, central): the row should show the new
`version` within a few seconds, and window D should list the replication events.

## 4. Failure cases (use window D)

On the Cluster page each node card has a **Crash** or **Recover** button. A crashed node answers
503 to everything except its status page, and does not run replication.

**F1 Central fails while replicating from a fragment.**
1. In D: Crash central.
2. In B (frag2): Edit a trip whose `pickup_month` is 1 to 6.
3. Expected: what happens to the write depends on the update strategy chosen in `DESIGN.md`
   section 2. The pending outbox of frag2 grows on the Cluster page.

**F2 Central recovers and applies the missed writes.**
1. In D: Recover central.
2. Expected: frag2's pending outbox goes back to 0, central's row shows the new `version`, and
   the Cluster log shows the replication and recovery events in order.

**F3 A fragment fails while replicating from central.**
1. In D: Crash frag2.
2. In A (central): Edit a trip with `pickup_month` 1 to 6.
3. Expected: central commits. Central's pending outbox grows (entries for frag2).

**F4 The fragment recovers and applies the missed writes.**
1. In D: Recover frag2.
2. Expected: central's pending outbox drains to 0 and frag2 shows the new `version`.

After each failure case run `go run ./cmd/dev demo` again. It must end with "Demo ready" and
`frag2 + frag3 = central`.

## 5. Between runs

- Different trip ids give clean `version` numbers. Use a fresh trip for each case.
- Full reset (about 2 minutes): `docker compose -f deploy/docker-compose.yml down -v`, then
  `go run ./cmd/dev setup`.

## 6. If something looks wrong

| Symptom | Check |
| :------ | :---- |
| Buttons answer "Choose an isolation level first." | pick a level in Transaction settings |
| 401 on Crash or Recover | the three nodes need the same `CLUSTER_SECRET` |
| A card says `unreachable` | that container or machine is down: `docker compose ps` |
| Numbers differ between nodes | wait for the pending outbox to reach 0, then run `demo` |
