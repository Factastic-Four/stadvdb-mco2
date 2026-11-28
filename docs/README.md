<div align="center">
  <h1 align="center">STADVDB MCO2</h1>
  <p>Distributed Database and Transaction Management: three MySQL nodes, our own replication and recovery, NYC TLC trip records.</p>

<a href="https://www.mysql.com/"><img src="https://img.shields.io/badge/MySQL-8-4479A1?style=flat-square&logo=mysql&logoColor=white" alt="MySQL" /></a>
<a href="https://www.docker.com/"><img src="https://img.shields.io/badge/Docker-Compose-2496ED?style=flat-square&logo=docker&logoColor=white" alt="Docker" /></a>
<a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go" /></a>
<a href="https://htmx.org/"><img src="https://img.shields.io/badge/htmx-2.0-3366CC?style=flat-square" alt="htmx" /></a>

</div>

---

###### Setup as of 10-19-26

---

## What This Is

A course project for STADVDB. The goal:

1. Run three nodes on separate machines: Node 1 (`central`) holds all rows, Node 2 (`frag2`) and Node 3 (`frag3`) hold non-overlapping fragments that together equal Node 1. Same schema on all three.
2. Write our own update, replication and recovery code (no MySQL native replication, no third-party replication tools).
3. Test three concurrency cases (concurrent reads, read + write, write + write) on each of the four isolation levels, and four failure cases (central or a fragment is down while replicating, and recovery). Every case runs at least 3 times with logged results.
4. Serve a web app on every node and write it up in the technical report, including its limitations.

**Status: runs on local Docker.** Replication, recovery, row locking and the test runner work. We have not deployed to CCS Cloud yet.

## Tech Stack

| Layer               | Technology                                          |
| :------------------ | :-------------------------------------------------- |
| **Database**        | MySQL 8 (Docker), one per node                      |
| **Backend**         | Go, standard library + `go-sql-driver/mysql` only   |
| **Frontend**        | Server-rendered `html/template` + htmx (vendored, embedded with `go:embed`) |
| **Deployment**      | Docker Compose (local), one binary configured by env vars |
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

Each page shows the role, UP/DOWN, database status, row count and pending outbox, with **Crash** and **Recover** buttons. Check liveness at `/healthz` and JSON status at `/api/status`. `/healthz` stays up during a simulated crash.

Stop with `docker compose -f deploy/docker-compose.yml down` (`make down`). Add `-v` to delete the databases.
