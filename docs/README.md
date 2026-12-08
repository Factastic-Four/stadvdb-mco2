<div align="center">
  <h1 align="center">STADVDB MCO2</h1>
  <p>Distributed Database and Transaction Management: three MySQL nodes, our own replication and recovery, NYC TLC trip records.</p>

<a href="https://www.mysql.com/"><img src="https://img.shields.io/badge/MySQL-8-4479A1?style=flat-square&logo=mysql&logoColor=white" alt="MySQL" /></a>
<a href="https://www.docker.com/"><img src="https://img.shields.io/badge/Docker-Compose-2496ED?style=flat-square&logo=docker&logoColor=white" alt="Docker" /></a>
<a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go" /></a>
<a href="https://htmx.org/"><img src="https://img.shields.io/badge/htmx-2.0-3366CC?style=flat-square" alt="htmx" /></a>

</div>

---

###### Updated 12-08-26

---

## What This Is

A course project for STADVDB. The goal:

1. Run three nodes on separate machines: Node 1 (`central`) holds all rows, Node 2 (`frag2`) and Node 3 (`frag3`) hold non-overlapping fragments that together equal Node 1. Same schema on all three.
2. Write our own update, replication and recovery code (no MySQL native replication, no third-party replication tools).
3. Test three concurrency cases (concurrent reads, read + write, write + write) on each of the four isolation levels, and four failure cases (central or a fragment is down while replicating, and recovery). Every case runs at least 3 times with logged results.
4. Serve a web app on every node and write it up in the technical report, including its limitations.

**Status: complete.** Deployed on three CCS Cloud machines and also runs on local Docker.

This is **Transaction Management in a Three-Node Distributed Database: Concurrency, Replication,
and Recovery** by Group 4: Nathan P. Trinidad, Ramil Carlos Ranara, Jann Miro Q. Quilantang,
Karl Deejay Q. Omandac and Stephen Jakobb G. Claro (De La Salle University). The sections below
summarize the technical report.

## Design

```mermaid
flowchart LR
  user([Browser]) --> n2 & n1 & n3
  n2["Node 2 frag2<br/>months 1-6"] <-->|replication, forwarding| n1["Node 1 central<br/>all months"]
  n1 <-->|replication, forwarding| n3["Node 3 frag3<br/>months 7-12"]
  n2 <-.->|forwarding when Node 1 is down| n3
```

- **Data:** a random sample of 300,000 trips from the 2025 NYC yellow and green taxi records
  (240,000 yellow, 60,000 green). As loaded, `frag2` held 151,234 rows and `frag3` 148,766.
- **Homogeneous:** every node runs MySQL 8.0 and the same Go program. A startup setting gives
  each its role.
- **Fragmentation:** horizontal, by pickup month. It is complete and disjoint, and the two
  fragments rebuild the full table. The pickup month cannot be edited, so trips never move.
- **Replication:** lazy and multi-master. Each trip has a copy on `central` and one on its owner
  fragment. We use no two-phase commit and no MySQL replication.
- **Trip IDs:** each node assigns new IDs from its own range (1, 2 and 3 billion), so they do not
  collide. Deletes only mark the row.
- **Transparency:** users never pick a node for a single trip. A node without the row forwards to
  `central`, or to the owner if `central` is down. The trip list shows local rows only.

### Update, replication and recovery

1. A write locks the row (`SELECT ... FOR UPDATE`), applies the change, adds 1 to `version` and
   saves a `PENDING` outbox row, all in one local transaction.
2. A background sender delivers outbox rows in order and retries, with a delay of up to
   10 seconds. A row stays `PENDING` until the target applies it.
3. The receiver keeps the higher version and skips older or duplicate changes. On a tie with
   different content, `central` wins and records it in `conflict_log`.
4. A node that comes back receives the rows its peers held for it and sends its own. Recovery is
   done when every outbox is empty and the copies match.

The default isolation level is **READ COMMITTED**. Details are in [Algorithms](./ALGORITHMS.md).

## Results

Each case ran three times. Cloud and laptop timings are not comparable.

| Cases | Where | What we saw |
| :---- | :---- | :---------- |
| C1 concurrent reads | Cloud | Reads never blocked each other at any level |
| C2 read + write | Cloud | Only READ UNCOMMITTED read uncommitted changes; SERIALIZABLE readers waited. `frag2` read its own old copy at every level |
| C2R repeated read | Laptop | RU and RC saw two different values; RR and SER saw the same value |
| C3 write + write | Cloud | Same-node writes ran one after the other; cross-node ties went to `central` |
| A1, A2 lock ablation | Laptop | Without the row lock, same-column updates (A2) lost a write in every run |
| F1 to F4 failures | Cloud | Held changes arrived after restart; outboxes emptied in under 1 s |
| F5 to F9 faults | Laptop | Crash after commit, resends, locked rows and a full restart all converged |

All 84 concurrency, ablation and load runs and all 27 failure runs passed and converged.

### Mixed load (12 clients, 20 s, 6 hot trips, laptop)

| Level | Row lock: tx/s | Row lock: lost writes | No lock: tx/s | No lock: lost writes | No lock: deadlocks |
| :---- | -------------: | --------------------: | ------------: | -------------------: | -----------------: |
| RU    | 510 | 32.5% | 577 | 41.6% | 0 |
| RC    | 497 | 33.3% | 583 | 54.9% | 0 |
| RR    | 466 | 33.5% | 520 | 55.6% | 0 |
| SER   | 550 | 32.9% | 645 | 35.4% | 1,288 |

Throughput is a three-run mean and varied too much between runs to rank the levels. Raw numbers
are in [`results-summary/`](../results-summary/README.md).

### What we concluded

- **READ COMMITTED with a row lock** is the default we would keep: no dirty reads and no
  same-node lost updates.
- **Isolation levels only work inside one node.** Cross-node conflicts show up at replication
  time, and the higher version wins even if it was not the later write.
- **The outbox kept writes safe through failures.** No write was lost in the failure runs.

## Limitations

- A node with more writes to a row wins over a later write. The conflict log records ties only.
- Copies can differ until the outbox empties, so reads can be stale.
- Locks cover one row. There are no transactions across rows or nodes.
- One stuck outbox row delays every row behind it for the same target.
- The outbox grows while a target is down. There is no snapshot rebuild.
- A restarted node accepts writes before it catches up, and such a write can be skipped.
- We did not test network partitions or a mix of database systems.
- If `central` times out after receiving a forwarded write, check the result before retrying.
- Security is basic: traffic is unencrypted and the web page contains the shared secret.

Possible next steps: better conflict rules, multi-row transactions, snapshot catch-up, per-row
queuing and a short catch-up gate on restart.

## Tech Stack

| Layer               | Technology                                          |
| :------------------ | :-------------------------------------------------- |
| **Database**        | MySQL 8 (Docker), one per node                      |
| **Backend**         | Go, standard library + `go-sql-driver/mysql` only   |
| **Frontend**        | Server-rendered `html/template` + htmx (vendored, embedded with `go:embed`); Bootstrap, Tom Select and Geist fonts from CDNs |
| **Deployment**      | Docker Compose (local and CCS Cloud), one binary configured by env vars |
| **Tooling**         | `gofmt`, `go vet`, `go test`, `make` (optional)     |
| **CI**              | GitHub Actions                                      |

## Documentation Index

- [Workflow and Contributing](./CONTRIBUTING.md): how we work, commit, and hand off. **Read this first.**
- [Infrastructure and CI](./INFRASTRUCTURE.md): Docker, environment variables, deploying on 3 machines, GitHub setup, troubleshooting.
- [Design decisions](./DESIGN.md), [Algorithms](./ALGORITHMS.md), [Test plan](./TEST-PLAN.md): the report material.
- [Demo script](./DEMO.md): click-by-click steps for the live demo.
- [Deploying on CCS Cloud](./DEPLOY-CLOUD.md): three machines, Docker or bare binary, checklist and rollback.
- [Cloud operations](./CLOUD-OPS.md): SSH setup and the `cmd/dev cloud` commands.
- [AI usage record](./AI-USAGE.md): per-member record for the report.

## Project Structure

| Directory           | Description                                                       |
| :------------------ | :---------------------------------------------------------------- |
| `cmd/node/`         | Node server (one binary, role chosen by env vars)                 |
| `cmd/testrunner/`   | Runs the concurrency and failure cases, writes `results/<stamp>.{log,json,csv}` |
| `notebooks/`        | `results.ipynb`: pass/fail table and conflict counts from the results CSV |
| `cmd/loadsample/`   | One-time bootstrap: loads the CSV into central and the fragments  |
| `cmd/dev/`          | `setup`, `nuke`, `stats` and `demo` helper commands (same on every OS) |
| `scripts/`          | `etl/build_clean.py` (download and clean TLC data), `build_sample.py` |
| `internal/`         | `config`, `db`, `fragment`, `sample` (CSV format), `harness` (test helpers), `testdb` (private test schema on the dev MySQL), `replication`, `recovery`, `txn`, `api`, `web` |
| `migrations/`       | SQL applied automatically when a node starts                      |
| `deploy/`           | Local and one-node Compose files, Dockerfile, env examples, `bare/` (no Docker) |
| `data/`             | Raw, cleaned and sample data. Contents are gitignored             |
| `results/`          | Test logs. Contents are gitignored                                |
| `report/`           | Technical report sources. PDFs are gitignored                     |
| `notes/`            | Working notes, test observations, meeting notes                   |
| `docs/`             | Team documentation                                                |

## Quick Setup

**Prerequisites:** [Git](https://git-scm.com/), [Docker Desktop](https://www.docker.com/products/docker-desktop/) (or Docker Engine with the Compose plugin), [Go](https://go.dev/dl/) 1.26+. `make` is optional. Windows users: use PowerShell and follow [Windows Setup](./CONTRIBUTING.md#211-windows-setup). New here? The full step-by-step guide is in [CONTRIBUTING.md](./CONTRIBUTING.md#2-getting-started-new-teammate).

```bash
go run ./cmd/dev setup     # .env, 3 MySQL + 3 nodes, sample load if data/sample.csv exists
go run ./cmd/dev nuke      # pre-flight: the same checks CI runs
go run ./cmd/testrunner    # writes results/<timestamp>.{log,json,csv}
go run ./cmd/testrunner -only C1-RU,F1 -runs 1   # a few cases, once each
uv sync --project scripts
uv run --project scripts python scripts/etl/build_clean.py   # download + clean TLC 2025
uv run --project scripts python scripts/build_sample.py      # data/sample.csv
go run ./cmd/dev stats     # rows per month, taxi type and fragment (CSV and nodes)
go run ./cmd/dev demo      # demo preflight: nodes, row counts, URLs (make demo)
go run ./cmd/dev cloudcheck [ENV_FILE]   # on a cloud machine: secret, local DB, /healthz of all nodes
make build-linux           # static linux/amd64 binaries in bin/ for machines without Docker or Go
```

That is the whole setup, the same in PowerShell, macOS and Linux (with `make`, the same steps are `make setup`, `make nuke`, `make run-tests`). Docker must be running first. `setup` does this:

0. Creates `.env` from `.env.example` if you have none.
1. Checks Docker is running.
2. Starts the three databases and three nodes and waits until they are healthy.
3. Loads `data/sample.csv` into central and the owning fragment, if the file exists (see [`data/README.md`](../data/README.md) to build it). Skipped otherwise.
4. Prints each node's row count and `Setup OK`.

The node pages:

| Node    | Web app                 | MySQL (host) |
| :------ | :---------------------- | :----------- |
| central | http://localhost:8081   | 3307         |
| frag2   | http://localhost:8082   | 3308         |
| frag3   | http://localhost:8083   | 3309         |

Each node page shows UP/DOWN, database status, row count and pending outbox in the top bar, with **Crash** and **Recover** buttons. The left panel has **Look up**, **Edit**, **Insert** and **Run case**; the right has the trips table above the **Log** and **Case run** tabs. The **Cluster** page shows all three nodes, a combined log and, on `central`, the conflict log. The page needs internet access for its CDN styles and scripts. F5 to F9 need direct database access, so they do not run from the web page on our cloud setup. Check liveness at `/healthz` and JSON status at `/api/status`. `/healthz` stays up during a simulated crash.

Stop with `docker compose -f deploy/docker-compose.yml down` (`make down`). Add `-v` to delete the databases.
