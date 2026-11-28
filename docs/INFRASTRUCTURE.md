###### Setup as of 10-19-26

---

# Infrastructure and Environment

Locally this project runs as six containers (three MySQL, three nodes). In deployment each node runs on its own machine. A GitHub Actions pipeline checks every push.

**Verification status.** The authoring machine had Go and GNU Make but no Docker (and rootless Podman failed with a `newuidmap` error). Verified here: `make -n` output, `go build`, `go vet`, `go test`, `go run ./cmd/testrunner`, `go run ./cmd/dev nuke`. **Not tested here:** every Docker/Compose command, the containers, the 3-machine deployment, the install commands for each OS, and the GitHub workflows (nothing has run on GitHub yet).

## 1. Architecture

```
  Browser ──> node-central :8081 ──> mysql-central :3307
  Browser ──> node-frag2   :8082 ──> mysql-frag2   :3308
  Browser ──> node-frag3   :8083 ──> mysql-frag3   :3309
                 (nodes talk to each other over HTTP on :8080 inside the compose network)
```

| Component        | How it runs                                   | Host port | Started by                          |
| :--------------- | :-------------------------------------------- | :-------- | :---------------------------------- |
| **mysql-central**| Docker container, `mysql:8.0`                 | 3307      | `docker compose ... up`             |
| **mysql-frag2**  | Docker container, `mysql:8.0`                 | 3308      | same                                |
| **mysql-frag3**  | Docker container, `mysql:8.0`                 | 3309      | same                                |
| **node-central** | Go binary in a container, `NODE_ROLE=central` | 8081      | same                                |
| **node-frag2**   | Go binary in a container, `NODE_ROLE=frag2`   | 8082      | same                                |
| **node-frag3**   | Go binary in a container, `NODE_ROLE=frag3`   | 8083      | same                                |

Inside the container network every node listens on 8080 and every MySQL on 3306 (`node-central:8080`, `mysql-central:3306`, ...). Central holds all rows; frag2 holds `pickup_month` 1-6; frag3 holds 7-12 (a default to confirm, see `DESIGN.md`).

## 2. Database Containers

Defined in `deploy/docker-compose.yml`. Each MySQL has its own named volume (`mysql-central-data`, `mysql-frag2-data`, `mysql-frag3-data`) and a healthcheck. Each node waits for its MySQL to be healthy and applies the migrations in `migrations/` on start. The dev root password is `mco2pass` and the database is `mco2`.

### Common operations

| Task | Command |
| :--- | :------ |
| Start everything | `docker compose -f deploy/docker-compose.yml up -d --build --wait` (`make up`) |
| Status | `docker compose -f deploy/docker-compose.yml ps` |
| Logs | `docker compose -f deploy/docker-compose.yml logs -f` (`make logs`) |
| Stop, keep data | `docker compose -f deploy/docker-compose.yml down` (`make down`) |
| Stop and delete all databases | `docker compose -f deploy/docker-compose.yml down -v` |
| Open a MySQL shell | `docker compose -f deploy/docker-compose.yml exec mysql-central mysql -uroot -pmco2pass mco2` |
| Reset one node's database | `down`, then `docker volume ls`, then `docker volume rm deploy_mysql-frag2-data` (the project name is normally `deploy`), then `up` again, then reload the sample |

### Gotchas

- The password is set on first initialisation only. If you change it, run `down -v`.
- The dev password lives in `deploy/docker-compose.yml`, `deploy/env/*.env` and `.env.example`. Change all of them for any cloud host. The app has no authentication: do not expose port 8080 publicly.
- "Node down" is a flag in the app (Crash button, `POST /admin/down`). MySQL keeps running.

## 3. Environment Variables

**Node** (set per container in `deploy/env/<role>.env`, or by hand on a machine):

| Variable | Meaning |
| :------- | :------ |
| `NODE_ROLE` | `central`, `frag2` or `frag3` (required) |
| `NODE_ID` | label shown in the UI, defaults to the role |
| `DATABASE_DSN` | go-sql-driver/mysql DSN of this node's MySQL (required) |
| `PEER_CENTRAL_URL`, `PEER_FRAG2_URL`, `PEER_FRAG3_URL` | base URLs of the nodes (read now, used once replication is implemented) |
| `LISTEN_ADDR` | required, for example `:8080` (the Docker files set it for you) |
| `DEFAULT_ISOLATION` | isolation level for trip requests that send no `?isolation=` (RU, RC, RR, SER or the full name). Empty means READ COMMITTED. The team sets it after the isolation experiment |
| `CLUSTER_SECRET` | optional shared secret. When set, `/admin/*` and `/internal/*` need the header `X-Cluster-Secret`; `/healthz` and `/api/status` stay open. Empty (the default in code) checks nothing. Use the same value on all three nodes |
| `PEER_TIMEOUT_MS` | timeout for node-to-node calls, 100 to 30000, default 2000. Anything else stops the node at startup |
| `LOCK_WAIT_SECONDS` | `innodb_lock_wait_timeout` set on the session of every trip transaction, 1 to 3600, default 5. A wait past it ends as a lock timeout conflict (409) |
| `REQUEST_TIMEOUT_SECONDS` | limit for one trip request, 1 to 3600, default 30. When it expires the transaction is cancelled and rolled back |

**Host tools** (`.env`, copied from `.env.example`; read by `cmd/dev`, `cmd/loadsample`, `cmd/testrunner` and by `make`):

| Variable | Used by | Default |
| :------- | :------ | :------ |
| `CENTRAL_DSN`, `FRAG2_DSN`, `FRAG3_DSN` | loadsample | none, so `.env` is required for the loader |
| `CENTRAL_URL`, `FRAG2_URL`, `FRAG3_URL` | testrunner, dev setup | `http://127.0.0.1:8081`, `8082`, `8083` |
| `SAMPLE_CSV` | loadsample, dev setup | `data/sample.csv` |

`.env` is gitignored. Never commit real credentials.

## 4. Go Environment

Go 1.26 or newer (`go.mod`). The node image builds inside Docker (`golang:1.26-alpine`), so Go is needed on the host only for the helper commands.

| Task | Command | make |
| :--- | :------ | :--- |
| Setup everything | `go run ./cmd/dev setup` | `make setup` |
| Pre-flight (what CI runs) | `go run ./cmd/dev nuke` | `make nuke` |
| Format | `gofmt -w .` | `make fmt` |
| Vet | `go vet ./...` | `make vet` |
| Unit tests | `go test ./...` | `make test` |
| Start the stack | `docker compose -f deploy/docker-compose.yml up -d --build --wait` | `make up` |
| Stop the stack | `docker compose -f deploy/docker-compose.yml down` | `make down` |
| Follow logs | `docker compose -f deploy/docker-compose.yml logs -f` | `make logs` |
| Load the sample | `go run ./cmd/loadsample` (reads the DSNs from the environment) | `make load-sample` |
| Run system tests | `go run ./cmd/testrunner` | `make run-tests` |

**Without make or `.env` in PowerShell**, pass the DSNs as flags (the backtick continues the line):

```powershell
go run ./cmd/loadsample -csv data/sample.csv `
  -central-dsn "root:mco2pass@tcp(127.0.0.1:3307)/mco2?parseTime=true" `
  -frag2-dsn   "root:mco2pass@tcp(127.0.0.1:3308)/mco2?parseTime=true" `
  -frag3-dsn   "root:mco2pass@tcp(127.0.0.1:3309)/mco2?parseTime=true"
```

`testrunner` flags: `-central`, `-frag2`, `-frag3`, `-runs` (default 3), `-out` (default `results`). Output: `results/<YYYYMMDD-HHMMSS>.log` and `.json`.

## 5. API Contracts

Every node serves the same endpoints.

| Endpoint | Behavior |
| :------- | :------- |
| `GET /` | htmx page: role, UP/DOWN, DB status, row count, pending outbox, log panel (refreshes every 2 s), Crash/Recover buttons |
| `GET /healthz` | `ok`. Stays 200 during a simulated crash (it is the container healthcheck) |
| `GET /api/status` | JSON: `role`, `node_id`, `up`, `db_ok`, `row_count`, `pending_outbox`, optional `error`. Does not touch the database while down |
| `POST /admin/down`, `POST /admin/up` | Toggle the simulated-crash flag. JSON `{"down": bool}`, or the status fragment for htmx |
| `POST /api/trips/{id}/read`, `/update`, `/delete` | Working and tested on local Docker. See [ALGORITHMS.md](./ALGORITHMS.md) section C |
| `POST /internal/replicate` | Working and tested on local Docker (`internal/replication`). See [ALGORITHMS.md](./ALGORITHMS.md) A.5 |

While down, every route except `/`, `/healthz`, `/api/status`, `/admin/*`, `/static/*` and `/fragments/*` answers 503.

## 6. Deploying on 3 Machines

Use one machine per role. With Docker, use `deploy/docker-compose.node.yml` as [DEPLOY-CLOUD.md](./DEPLOY-CLOUD.md) describes. The steps below set up a node by hand, with the env vars from section 3. Replication and recovery work on local Docker. We have not tested these steps on three machines.

1. **MySQL.** Install MySQL 8, or run it bound to localhost. A database named `mco2` must exist (compose creates it; the node does not):
   ```bash
   docker run -d --name mco2-mysql -e MYSQL_ROOT_PASSWORD='<choose-a-password>' -e MYSQL_DATABASE=mco2 \
     -p 127.0.0.1:3306:3306 -v mco2-mysql-data:/var/lib/mysql mysql:8.0
   ```
2. **Binary.** `CGO_ENABLED=0 go build -o node ./cmd/node`, or `docker build -f deploy/Dockerfile -t mco2-node .` and run with `--network host` on Linux. We publish no image, so build it on each machine. For systemd, copy the `go build` binary to `/opt/mco2/bin/node-linux-amd64` and use `deploy/bare/node.service`.
3. **Environment** (start from `deploy/env/<role>.env`; use `127.0.0.1` for MySQL and the other machines' addresses for `PEER_*`):
   ```bash
   set -a; . ./frag2.env; set +a
   ./node
   ```
4. **Ports.** 8080/tcp (or your `LISTEN_ADDR`): open to the other two nodes and to whoever runs `testrunner`. MySQL 3306: bound to localhost, not public. Load each machine's data locally with `loadsample -node ROLE` (no remote MySQL access needed): see [DEPLOY-CLOUD.md](./DEPLOY-CLOUD.md). Without `-node`, `loadsample` still loads all three databases from one machine.
5. **Verify** from each node to each other node:
   ```bash
   curl http://<other-host>:8080/healthz
   curl http://<other-host>:8080/api/status
   ```
6. **Test** from any machine that reaches all three: `go run ./cmd/testrunner -central http://<central>:8080 -frag2 http://<frag2>:8080 -frag3 http://<frag3>:8080`.

Checklist:

- [ ] MySQL 8 on each machine, database `mco2` exists, not exposed publicly
- [ ] Correct `NODE_ROLE` per machine (one each of central, frag2, frag3)
- [ ] `DATABASE_DSN` points at the local MySQL, `PEER_*` at the other machines
- [ ] `/healthz` returns `ok` from every node to every node
- [ ] Sample loaded; central row count = frag2 + frag3
- [ ] Dev password `mco2pass` replaced everywhere

## 7. CI Pipeline (GitHub Actions)

| Workflow          | File                                   | Trigger                                  | Responsibility                                          |
| :---------------- | :------------------------------------- | :--------------------------------------- | :------------------------------------------------------ |
| **CI**            | `.github/workflows/ci.yml`             | Push or PR to `master`                   | `gofmt -l .` must be empty, `go vet`, `go build`, `go test` |
| **Sync Project**  | `.github/workflows/sync-project-status.yml` | A lifecycle label is added to an issue | Moves the issue's card to the matching Status column |
| **QA Handoff**    | `.github/workflows/qa-handoff.yml`     | Push to `master` with `#qa` in the message | Labels the issue `qa-pending`, assigns the author, comments, pings Discord, moves the board card |

`ci.yml` is the Go version of MCO1's CI; the other two are copied from MCO1 unchanged. CI has one job (`go`) and a concurrency group so a newer push cancels the older run. It does not start Docker or MySQL, so replication, recovery and the testrunner cases are not covered by CI. Run them locally (see `CONTRIBUTING.md`, Pre-Flight Checklist). To add MySQL later, add a `services: mysql` block to the `go` job.

## 8. One-Time GitHub Setup (Repo Admin)

Do this once for the repo (`Factastic-Four/stadvdb-mco2`). The QA Handoff workflow only works if the labels exist.

**Labels** (GitHub CLI):

```bash
gh label create to-do        --color 0E8A16 --description "Spec ready"
gh label create in-progress  --color FBCA04 --description "Someone is coding"
gh label create qa-pending   --color 1D76DB --description "On master, waiting for review"
gh label create qa-failed    --color D93F0B --description "Review found problems"
gh label create completed    --color 5319E7 --description "Verified and done"
```

**Branch and Actions settings:** default branch `master`. Leave workflow permissions at the default (the QA Handoff workflow requests `issues: write` itself). Optionally require the `go` check on `master`.

**Secrets and variables** (Settings, Secrets and variables, Actions). GitHub never shows or exports a secret's value, so secrets cannot be copied from MCO1 with `gh`: set them again from the original values.

| Name | Kind | Purpose | Note |
| :--- | :--- | :------ | :--- |
| `DISCORD_WEBHOOK_URL` | secret | QA role ping | Plain webhook URL, without `/github`. The MCO1 value can be reused if it is the same channel |
| `DISCORD_QA_ROLE_ID` | variable | QA role to mention | Not secret. Same value as MCO1 if it is the same Discord role |
| `PROJECT_TOKEN` | secret | Lets the workflows write the org Project | The MCO1 token can be reused if it still has access to the new board |
| `PROJECT_NUMBER` | variable | Number of the project board | `1`: MCO2 reuses the same org board as MCO1 (https://github.com/orgs/Factastic-Four/projects/1) |

```bash
gh secret set DISCORD_WEBHOOK_URL --repo Factastic-Four/stadvdb-mco2    # prompts for the value
gh secret set PROJECT_TOKEN       --repo Factastic-Four/stadvdb-mco2
gh variable set DISCORD_QA_ROLE_ID --repo Factastic-Four/stadvdb-mco2 --body "<role id>"
gh variable set PROJECT_NUMBER     --repo Factastic-Four/stadvdb-mco2 --body 1
```

If any of these is missing, the ping or board step prints a warning and skips itself; nothing else breaks. Never commit the webhook URL or token.

**Project board (kanban):** MCO2 shares the org board used by MCO1 (project 1), which already has the five Status options (`To Do`, `In Progress`, `QA Pending`, `QA Failed`, `Completed`). Once: open the project, link the `stadvdb-mco2` repository to it, and turn on "Auto-add to project" for it. Issues from both repos then land on the same board. Both workflows call `.github/scripts/sync-project-status.cjs` to move cards.

## 9. Troubleshooting

All fixes are not tested here.

| Symptom | Likely cause and fix |
| :------ | :------------------- |
| `docker: command not found` | Docker not installed or not on PATH. Install it (CONTRIBUTING 2.1); on Windows start Docker Desktop |
| `permission denied ... /var/run/docker.sock` | `sudo usermod -aG docker $USER`, then re-login or `newgrp docker`; check `systemctl status docker` |
| `docker: 'compose' is not a docker command` | Install the Compose v2 plugin (`docker-compose-plugin`). Old v1 `docker-compose` is unsupported: if you must, `make up COMPOSE="docker-compose -f deploy/docker-compose.yml"` (v1 may lack `--wait`) |
| `port is already allocated` | Another program uses 8081, 8082, 8083, 3307, 3308 or 3309. Linux: `ss -ltnp \| grep :8081`; macOS: `lsof -nP -iTCP:8081 -sTCP:LISTEN`; Windows: `netstat -ano \| findstr :8081` then `taskkill /PID <PID> /F`. Or change the left side of `ports:` in the compose file and the URLs/DSNs in `.env`. A leftover stack: `docker compose -f deploy/docker-compose.yml down` |
| `setup` or `up --wait` times out, container unhealthy | MySQL is slow on first start (the healthcheck allows about 100 s). Check the logs, rerun. If it keeps failing: `down -v` and retry; check disk space |
| A `node-*` container keeps restarting | `docker compose -f deploy/docker-compose.yml logs node-central`. Missing env (`NODE_ROLE must be ...`, `DATABASE_DSN is required`), a CRLF-corrupted `deploy/env/*.env`, or MySQL unreachable (the node retries about 60 s) |
| `loadsample` says `missing DSN for ...` | No `.env`. Run `go run ./cmd/dev setup` or `cp .env.example .env` (PowerShell: `Copy-Item .env.example .env`) |
| `loadsample`: `unexpected CSV header` or file not found | The CSV must match `data/README.md`; default path `data/sample.csv` |
| `nuke` fails on Format | Run `gofmt -w .` (`make fmt`) and commit |
| CI fails on `master` | The person who pushed fixes it right away |
| `make: command not found` (Windows) | Use the `go run` / `docker compose` commands in section 4 |
| Slow builds or MySQL on Windows | Repo is under `/mnt/c/...` in WSL. Clone into the WSL filesystem |
| Podman instead of Docker | Untested. Try `make up COMPOSE="podman compose -f deploy/docker-compose.yml"`; `up --wait` may behave differently. Rootless Podman did not start on the authoring machine. Docker is the supported path |
| Changed the dev password and nothing changed | The password is set on first initialisation only: `down -v` |

### Cluster secret: basic protection only

`CLUSTER_SECRET` keeps casual or accidental calls away from `/admin/*` and `/internal/*`. It is
not real security. The web page embeds the secret in its `hx-headers` attribute so the Crash and
Recover buttons work, so anyone who can open a node's page can read it. Traffic is plain HTTP
without TLS, and the dev value in `deploy/env/*.env` and `.env.example` is public. Set your own
value on the three machines and keep the nodes on a private network.
