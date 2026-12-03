###### Setup as of 12-03-26

---

# Deploying on CCS Cloud (three machines)

The same code runs in local Docker and on the cloud. The cloud is three CCS Cloud Proxmox LXC
machines on the private network `10.20.0.0/16`. Each runs `deploy/docker-compose.node.yml`: one
node and its own MySQL in containers.

## 1. The setup

| Machine | SSH alias | Role | App port |
| :------ | :-------- | :--- | :------- |
| server0 | `s0` | central | 8080 |
| server1 | `s1` | frag2 | 8080 |
| server2 | `s2` | frag3 | 8080 |

The three nodes talk to each other only over HTTP. Each MySQL stays inside its own machine's
compose network. SSH setup and the local files are in [CLOUD-OPS.md](./CLOUD-OPS.md) and
[TEAM-ACCESS.md](./TEAM-ACCESS.md).

## 2. Ports and public access

| Port on the machine | Goes to | Use |
| :------------------ | :------ | :-- |
| 8080 (`NODE_PORT`) | node 8080 | node to node, and the SSH tunnel |
| 80 | node 8080 | the public links |
| MySQL 3306 | not published | only the node on the same machine |

Each machine has a forwarded SSH port and a forwarded HTTP port. The cluster owner has the
addresses. They are not stored in git.

There is **no read-only public listener**. Port 80 serves the **full UI**: writes, Run case and
Crash/Recover. Anyone with a public link can change data and crash nodes. `PUBLIC_ADDR`,
`PUBLIC_CRASH_TOKEN` and `PUBLIC_CRASH_SECONDS` were removed in commit `305110a`. The code no
longer reads them.

## 3. Cloud commands

Run them from the repo root on your laptop. They use SSH, `deploy/cloud/hosts.json` and the env
files in `deploy/cloud-env/`. Git ignores both.

| `go run ./cmd/dev cloud ...` | What it does |
| :--------------------------- | :----------- |
| `status` | containers and `/api/status` of all three |
| `push-env` | copies each env file to its machine, mode 600 |
| `pull` | `git pull --ff-only` on all three |
| `up` | `pull`, then `docker compose ... up -d --build --wait` |
| `load` | builds and runs `loadsample` on all three |
| `check` | runs `cloudcheck` on all three |
| `tunnel` | forwards `localhost:8081` to `8083` to the three nodes |
| `logs ROLE` | follows the node log of `central`, `frag2` or `frag3` |
| `redeploy` | `pull`, `up`, `check` |
| `reset` | **DANGEROUS: deletes all data**, then starts and loads. Asks for `yes`. Does not pull |

## 4. First deploy

1. Each machine needs the repo cloned at `~/stadvdb-mco2`, and Docker with the Compose plugin.
2. On your laptop, make `central.env`, `frag2.env` and `frag3.env` in `deploy/cloud-env/`. Start
   from `deploy/env/*.cloud.env.example`. Use the **same** `PEER_*` URLs and `CLUSTER_SECRET` in
   all three. Use a password with letters and digits only.
3. Each machine needs `data/sample.csv`. The repo has `data/sample.csv.gz`. On each machine run
   `gunzip -k data/sample.csv.gz` in the repo folder.
4. Run `cloud push-env`, `cloud up`, `cloud load`, then `cloud check`.

`loadsample` loads only that machine's rows: central gets every row, frag2 months 1 to 6, frag3
months 7 to 12.

The compose project is named `mco2-node`, so it never clashes with the local three-node setup.

## 5. Bare binary mode (per machine)

The CCS Cloud setup does not use this mode. The code still supports it.

No Docker needed. You need MySQL 8 on the machine: follow `deploy/bare/mysql-setup.md`.

On your laptop, build static Linux binaries (no Go needed on the machines):

```bash
make build-linux       # bin/node-linux-amd64, bin/loadsample-linux-amd64, bin/dev-linux-amd64
```

For each machine:

```bash
ssh YOU@MACHINE 'mkdir -p ~/mco2/bin ~/mco2/data'
scp bin/*-linux-amd64 YOU@MACHINE:mco2/bin/
scp deploy/bare/run-node.sh YOU@MACHINE:mco2/
scp deploy/env/ROLE.cloud.env YOU@MACHINE:mco2/node.env
scp data/sample.csv YOU@MACHINE:mco2/data/
```

On the machine:

```bash
cd ~/mco2 && chmod 600 node.env
set -a; . ./node.env; set +a
SAMPLE_CSV=data/sample.csv ./bin/loadsample-linux-amd64 -node ROLE
./run-node.sh node.env            # starts the node in the foreground
```

To keep it running after you log out, use the systemd unit in `deploy/bare/node.service`
(copy the binary to `/opt/mco2/bin`, the env file to `/etc/mco2/node.env`, and follow the comments
in the unit file).

## 6. Check it works

```bash
go run ./cmd/dev cloud status
go run ./cmd/dev cloud check
```

`check` prints a `pass` or `FAIL` line, with a hint, for the cluster secret, the local database
and `/healthz` of all three nodes. In bare mode run `./bin/dev-linux-amd64 cloudcheck node.env`
on each machine.

Then keep `go run ./cmd/dev cloud tunnel` open and, in a second terminal:

```bash
go run ./cmd/dev demo
```

It must end with `Demo ready` and `frag2 + frag3 = central`. The URLs in `.env` must be
`localhost:8081` to `8083`. Open `http://localhost:8081/cluster` for the cluster view.

## 7. Failure cases on real machines

- The Crash and Recover buttons set the **simulated** crash flag: the process and MySQL keep
  running. This is the default (`CRASH_MODE=flag`).
- A real stop (stop the container or the service) is only possible from a machine that can control
  it. The testrunner's `CRASH_MODE=docker` runs `docker stop` and `docker start` on the machine
  where the testrunner runs, so it works for the local setup but not for containers on other
  machines. For remote machines either use the flag, or stop the service by hand over SSH
  (`docker compose ... stop node` or `sudo systemctl stop mco2-node`) and say so in the report.

## 8. Rollback

| Problem | What to do |
| :------ | :--------- |
| a node is broken after a change | Docker: `git checkout <last good commit>`, then `docker compose ... up -d --build node`. Bare: put the previous `node-linux-amd64` back and restart. After a rollback, run `git switch master` on each machine before the next `cloud up`, or the pull fails. |
| the data is wrong or half loaded | `docker compose ... down -v` (Docker) or `DROP DATABASE mco2; CREATE DATABASE mco2;` (bare), start the node (it recreates the tables), then run `loadsample -node ROLE` again |
| `loadsample` was run twice | harmless: inserting an existing `trip_id` changes nothing |
| a wrong secret or address | fix the env file on the machine, restart the node, run `cloudcheck` again |
| the demo must run now and the cloud does not work | use the local setup: `go run ./cmd/dev setup` on one laptop |

Keep a copy of the previous binary or commit hash before each change.

## 9. Security notes

`CLUSTER_SECRET` is basic protection only (see `DESIGN.md`, limitations). Traffic is plain HTTP,
and the web page contains the secret so the buttons can work. The public links expose that
page, so share them only as needed. Change the secret and the database password, and never commit env
files with real values.
