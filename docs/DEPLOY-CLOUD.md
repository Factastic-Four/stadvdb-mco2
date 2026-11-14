###### Setup as of 11-14-26

---

# Deploying on CCS Cloud (three machines)

The same code runs in local Docker and on separate machines. We do not yet know what the CCS Cloud
gives us (VMs or containers, Docker allowed or not), so this page covers both ways:

| Mode | When | What runs on each machine |
| :--- | :--- | :------------------------ |
| **Docker** | Docker is allowed | `deploy/docker-compose.node.yml`: the node and its own MySQL in containers |
| **Bare binary** | no Docker | the `node` binary plus a MySQL 8 installed on the machine |

Either way, each machine is one node (central, frag2 or frag3) with **its own local MySQL**. The
three nodes talk to each other only over HTTP on the node port.

## 1. Questions for the CCS Cloud admins

Ask these before building anything. Write the answers next to each question.

| Question | Why it matters |
| :------- | :------------- |
| Do we get VMs or containers? | decides the mode: a VM can run either, a container usually cannot run Docker |
| Is Docker (and Compose) allowed? | Docker mode needs it, otherwise use the bare binary |
| Do we get SSH access, and with which user? | needed to copy files and read logs |
| Do we need a VPN to reach the machines? | the three of us and the demo laptop must reach them |
| Which ports are open between our machines? | the node port must be open between all three machines |
| Is public access possible for the demo? | otherwise the demo laptop must be on the VPN or the campus network |
| How long does a request take, and is there a request timeout? | a proxy that cuts requests at 5 s breaks the `hold_ms` demos (up to 10 s) |
| What are the disk and memory limits? | MySQL with the 300000-row sample needs a few hundred MB of disk and about 1 GB of memory |
| Can we install packages (`apt`) or only use what is there? | bare mode needs MySQL 8 |
| Do the machines keep their IP address after a restart? | the `PEER_*` URLs contain the addresses |

## 2. Ports

| Port | Who must reach it | Published? |
| :--- | :---------------- | :--------- |
| node HTTP, default 8080 | the **other two nodes**, plus whoever opens the web page or runs the demo | yes |
| MySQL 3306 | only the node on the **same machine** | **no**: bound to localhost, or inside the Docker network |

Never open 3306 to the network. Docker mode does not publish it at all.

## 3. Before you start (on your laptop)

1. Build the sample once: see `data/README.md`. All three machines must get the **same**
   `data/sample.csv`.
2. For each machine, copy its example env file and fill it in. The files are ignored by git, so
   addresses and secrets are never committed:

   ```bash
   cp deploy/env/central.cloud.env.example deploy/env/central.cloud.env
   cp deploy/env/frag2.cloud.env.example deploy/env/frag2.cloud.env
   cp deploy/env/frag3.cloud.env.example deploy/env/frag3.cloud.env
   ```

   Replace every `CHANGE_ME_...` and `*_IP`. Use the **same** `PEER_*` URLs and the **same**
   `CLUSTER_SECRET` on all three. Use a password with letters and digits only.
3. Never commit a `*.cloud.env` file, and do not paste real addresses or secrets into issues or
   documents.

## 4. Docker mode (per machine)

Needs Docker with the Compose plugin. Repeat on each machine with its own env file (`ROLE` is
`central`, `frag2` or `frag3`).

```bash
git clone <repo-url> mco2 && cd mco2
scp YOU@LAPTOP:mco2/deploy/env/ROLE.cloud.env deploy/env/        # or create it by hand
mkdir -p data && scp YOU@LAPTOP:mco2/data/sample.csv data/

docker compose -f deploy/docker-compose.node.yml --env-file deploy/env/ROLE.cloud.env \
  up -d --build --wait
docker compose -f deploy/docker-compose.node.yml --env-file deploy/env/ROLE.cloud.env \
  run --rm loadsample
```

`loadsample` runs inside the compose network, so MySQL needs no remote access. It loads only this
node's rows (`-node ROLE`): central gets every row, frag2 months 1 to 6, frag3 months 7 to 12.
The split comes from `internal/fragment`. It prints `loaded into ROLE: N rows`.

Useful commands (same `-f` and `--env-file` options as above):

```bash
docker compose ... ps              # state of the two containers
docker compose ... logs -f node    # node log
docker compose ... restart node    # restart only the node
docker compose ... down            # stop, keep the data
docker compose ... down -v         # stop and delete the database
```

The compose project is named `mco2-node`, so it never clashes with the local three-node setup.

## 5. Bare binary mode (per machine)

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

On each machine, with its env file:

```bash
./bin/dev-linux-amd64 cloudcheck node.env     # bare mode, no Go needed
go run ./cmd/dev cloudcheck deploy/env/ROLE.cloud.env     # where Go is installed
```

It prints a `pass` or `FAIL` line, with a hint, for the cluster secret, the local database and
`/healthz` of all three nodes, and exits non-zero if any check fails. Run it on all three machines.

Firewall check by hand, from **each** machine to the **other two** (use the real addresses):

```bash
curl -sS -m 5 http://CENTRAL_IP:8080/healthz
curl -sS -m 5 http://FRAG2_IP:8080/healthz
curl -sS -m 5 http://FRAG3_IP:8080/healthz
```

Each must print `ok`. `Connection refused` means the node is not running there. A hang or
`timed out` means a firewall or the VPN blocks the port. Also check, on each machine, that MySQL is
not exposed: `sudo ss -ltn | grep 3306` must not show `0.0.0.0`.

Then, from the laptop that runs the demo (put the three addresses in its `.env` as `CENTRAL_URL`,
`FRAG2_URL`, `FRAG3_URL`):

```bash
go run ./cmd/dev demo
```

It must end with `Demo ready` and `frag2 + frag3 = central`. Open `http://CENTRAL_IP:8080/cluster`
for the cluster view. Both `demo` and `testrunner` talk only to the node HTTP ports, so they need
no database access.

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
| a node is broken after a change | Docker: `git checkout <last good commit>`, then `docker compose ... up -d --build node`. Bare: put the previous `node-linux-amd64` back and restart |
| the data is wrong or half loaded | `docker compose ... down -v` (Docker) or `DROP DATABASE mco2; CREATE DATABASE mco2;` (bare), start the node (it recreates the tables), then run `loadsample -node ROLE` again |
| `loadsample` was run twice | harmless: inserting an existing `trip_id` changes nothing |
| a wrong secret or address | fix the env file on the machine, restart the node, run `cloudcheck` again |
| the demo must run now and the cloud does not work | use the local setup: `go run ./cmd/dev setup` on one laptop |

Keep a copy of the previous binary or commit hash before each change.

## 9. Security notes

`CLUSTER_SECRET` is basic protection only (see `DESIGN.md`, limitations). Traffic is plain HTTP,
and the web page contains the secret so the buttons can work. Keep the nodes on the VPN or a
private network if you can, change the secret and the database password, and never commit env
files with real values.
