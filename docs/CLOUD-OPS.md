# Cloud Operations

How to manage the three cloud VMs from your laptop. It works on Windows, macOS and Linux.

| Alias | Role |
| :---- | :--- |
| `s0` | central |
| `s1` | frag2 |
| `s2` | frag3 |

You need Git, Go 1.26+ and the OpenSSH client (`ssh`, `scp`). You do not need Docker.

Ask a teammate for these. Send them privately and never commit them:

- the SSH host, port and user of each VM
- the private IP of each VM
- the files `central.env`, `frag2.env` and `frag3.env`

## 1. Add your SSH key

Make a key if you have none. This is the same on every system.

```bash
ssh-keygen -t ed25519
```

Send the **public** key to a teammate who has access. It is the one line in `.ssh/id_ed25519.pub`
in your home folder. Never send the file without `.pub`.

The teammate runs this three times, with `s0`, `s1` and `s2`. Replace `PUBLIC_KEY` with your line.
It is safe to run twice.

```bash
ssh s0 "grep -qxF 'PUBLIC_KEY' ~/.ssh/authorized_keys || echo 'PUBLIC_KEY' >> ~/.ssh/authorized_keys"
```

## 2. SSH config

Put this in your SSH config file. Replace the values in capitals.

- macOS and Linux: `~/.ssh/config`
- Windows (OpenSSH): `C:\Users\YOUR_NAME\.ssh\config` (no `.txt` ending)

```
Host s0
  HostName SSH_HOST
  Port S0_PORT
  User VM_USER
  IdentityFile ~/.ssh/id_ed25519

Host s1
  HostName SSH_HOST
  Port S1_PORT
  User VM_USER
  IdentityFile ~/.ssh/id_ed25519

Host s2
  HostName SSH_HOST
  Port S2_PORT
  User VM_USER
  IdentityFile ~/.ssh/id_ed25519
```

Now connect to each one once. Type `yes` to trust the host.

```bash
ssh s0 hostname
ssh s1 hostname
ssh s2 hostname
```

The commands below never ask for a password. If your key has a passphrase, load it first:

- macOS and Linux: `ssh-add ~/.ssh/id_ed25519`
- Windows, in PowerShell as administrator (once):
  `Set-Service ssh-agent -StartupType Automatic; Start-Service ssh-agent`.
  Then in a normal PowerShell: `ssh-add $env:USERPROFILE\.ssh\id_ed25519`

## 3. Local files

Run everything from the repository root.

1. Copy `deploy/cloud/hosts.example.json` to `deploy/cloud/hosts.json`.
2. Put the private IP of each VM in `address`. The tunnel uses it.
3. Put the three env files in `deploy/cloud-env/`.

Git ignores `hosts.json` and `deploy/cloud-env/`.

## 4. Commands

| Command | What it does |
| :------ | :----------- |
| `go run ./cmd/dev cloud status` | containers and `/api/status` (row counts) of all three |
| `go run ./cmd/dev cloud push-env` | copies each env file to its VM, mode 600 |
| `go run ./cmd/dev cloud pull` | `git pull --ff-only` on all three |
| `go run ./cmd/dev cloud up` | pull, then build and start all three |
| `go run ./cmd/dev cloud load` | loads `data/sample.csv` on all three |
| `go run ./cmd/dev cloud check` | runs `cloudcheck` on all three |
| `go run ./cmd/dev cloud tunnel` | opens the web pages on your laptop |
| `go run ./cmd/dev cloud logs ROLE` | follows the node log of `central`, `frag2` or `frag3` |
| `go run ./cmd/dev cloud redeploy` | pull, up, check |
| `go run ./cmd/dev cloud reset` | **DANGEROUS: deletes all data**, then starts and loads. Asks for `yes` |

- The three VMs run at the same time. Each output line starts with the VM name.
- If one VM fails, the others finish that step. Then the command stops with an error.
- Every command except `reset` is safe to run again. `reset` deletes all data.
- `up` and `redeploy` pull first: `git pull --ff-only` in `~/stadvdb-mco2` on each VM. They do
  not send your laptop's code. Push first. If a pull fails on any VM, nothing is started.
- `reset` does not pull. It builds the code already on each VM.
- `load` needs `data/sample.csv` on each VM (`gunzip -k data/sample.csv.gz`). Run `up` before
  the first `load`.
- Stop `logs` and `tunnel` with Ctrl+C.

## 5. Web pages

Run `cloud tunnel` and keep it open.

| Node | URL |
| :--- | :-- |
| central | http://localhost:8081 |
| frag2 | http://localhost:8082 |
| frag3 | http://localhost:8083 |

The local Docker setup uses the same ports. Stop it first (`make down`).

While the tunnel is open, tools that use `localhost:8081` to `8083` reach the **cloud**.

The F5 to F9 cases do not work on the cloud. They need direct access to all three databases.

## 6. Public access

Each node also publishes port 80 (`80:8080` in `deploy/docker-compose.node.yml`). The public
links go there and show the **full UI**: writes, Run case and Crash/Recover.

| Variable | State |
| :------- | :---- |
| `NODE_PORT` | host port for the node, default 8080 |
| `PUBLIC_ADDR`, `PUBLIC_CRASH_TOKEN`, `PUBLIC_CRASH_SECONDS` | removed in `305110a`, not read |

There is no read-only view and no switch that turns the public crash off.

**Before any test pass:**

1. Make sure nobody uses the public links. Anyone with a link can crash a node or change data.
2. Tell the team that a test pass is starting. Nobody presses Crash or Recover.
3. Run `cloud status`. All three must show `"up":true`.

## 7. Be careful

- Tell the team before `up`, `redeploy`, `reset` or `push-env`. Others may be testing.
- Use the team's env files. Do not make new passwords. A database keeps the password it was
  created with, so a different one stops the node from connecting.
- `push-env` overwrites the env file on the VM. Run `up` afterwards to apply it.
