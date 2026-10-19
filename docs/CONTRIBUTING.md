###### Setup as of 10-19-26

---

# Coding Standards, Workflow, and Contributing Guidelines

This document defines how we build, test, and hand off work as a team. It follows the same workflow as `stadvdb-mco1`, so anyone who did MCO1 already knows it. All team members follow it so CI stays green, tracking stays clear, and anyone can pick up anyone else's work.

The project uses **Trunk-Based Development (TBD)**. Everyone works on the `master` branch. Commits are small, and `master` must always pass CI.

> Verification note: nothing in this repo has been pushed to GitHub yet, so the workflows in `.github/` have not run, and the Docker steps below were written on a machine without Docker. Treat both as untested until someone confirms them, and fix the docs in the same commit that fixes the problem.

---

## Table of Contents

- [1. Team Workflow](#1-team-workflow)
  - [Issue Lifecycle (Board Progression)](#issue-lifecycle-board-progression)
  - [Chronological Execution](#chronological-execution)
- [2. Getting Started (New Teammate)](#2-getting-started-new-teammate)
  - [Prerequisites](#21-prerequisites)
  - [First-Time Setup](#22-first-time-setup)
  - [The Data](#23-the-data)
  - [Verify Your Setup](#24-verify-your-setup)
  - [Join the Workflow](#25-join-the-workflow)
  - [Daily Routine](#26-daily-routine)
- [3. Developer Guide](#3-developer-guide)
  - [Pre-Flight Checklist](#pre-flight-checklist)
  - [Code Style and Formatting](#code-style-and-formatting)
  - [Naming Conventions](#naming-conventions)
  - [Project Rules](#project-rules)
  - [Database and SQL Conventions](#database-and-sql-conventions)
  - [Writing Tests](#writing-tests)
  - [Commit Message Standards](#commit-message-standards)
- [4. Academic Integrity](#4-academic-integrity)
- [5. Directory Guide](#5-directory-guide)
- [6. Ownership](#6-ownership)

---

## 1. Team Workflow

### Issue Lifecycle (Board Progression)

An issue has exactly one status label at any time.

| Step  | Label         | Description                                           | Set By           |
| :---- | :------------ | :---------------------------------------------------- | :--------------- |
| **1** | `to-do`       | The specification is ready for development            | Whoever writes it |
| **2** | `in-progress` | Someone is working on the issue                       | Developer        |
| **3** | `qa-pending`  | The code is on `master` and waits for review          | Automation       |
| **4** | `qa-failed`   | The reviewer found problems. Back to the developer    | Reviewer         |
| **5** | `completed`   | The work is verified and complete                     | Reviewer         |

Automation handles step 3. Everything else is set by hand on the GitHub issue. The labels must exist first: see [INFRASTRUCTURE.md, One-Time GitHub Setup](./INFRASTRUCTURE.md#8-one-time-github-setup-repo-admin).

> **Reviewer.** Nobody verifies their own work. The reviewer is any teammate other than the author, who checks the acceptance criteria and, just as important, can explain the change back.

### Chronological Execution

#### Step 1: Definition

**Action:** Create an issue with the **Task / Feature Request** template.
**Requirement:** Include clear Acceptance Criteria (AC), so a teammate can finish the task without asking you questions.
**Label:** `to-do` (the template sets it).

#### Step 2: Development

**Action:** Pull the latest `master`, assign yourself, and code.
**Label:** Move the issue to `in-progress`.
**Push:** Small commits, often. Never push something that breaks CI.

#### Step 3: QA Handoff

When the AC is met, make the final commit with the magic syntax:

```
feat(replication): enqueue outbox rows on update #qa refs #12
```

**Automation:** The `QA Handoff` workflow does these actions:

1. It assigns you to the issue
2. It clears old status labels
3. It sets the label to `qa-pending`
4. It posts a comment with your commit link and review instructions

If you use `#qa` without an issue number, or with a number that does not exist, the workflow opens a new `[QA Request]` issue for you instead.

#### Step 4: Verification

**Action:** The reviewer pulls `master`, runs the change locally, and checks it against the AC.

**Result (Pass):** Change the label to `completed` and close the issue.

**Result (Fail):**

1. Change the label to `qa-failed`. This is a high-priority to-do item.
2. Write a comment with the steps to reproduce, expected behavior, actual behavior, and logs.
3. Assign the issue back to the developer.

Bugs found outside a handoff go in a **Bug Report** issue (label `qa-failed`).

#### Step 4.5: The Fix Cycle

`qa-failed` issues have priority over new work. Move the label back to `in-progress`, fix it, and push with `#qa refs #<issue>` to send it back for review.

**Branches.** Like MCO1, we commit straight to `master`. If you do use a short-lived branch for risky work, name it `feature/<topic>`, `fix/<topic>` or `docs/<topic>`, keep it to one task, and merge it back to `master` quickly.

---

## 2. Getting Started (New Teammate)

Do these in order. Each step has a check, so you know it worked before moving on. If you get stuck, see [Troubleshooting](./INFRASTRUCTURE.md#9-troubleshooting) before asking.

### 2.1 Prerequisites

Install these tools first.

| Tool                                                       | Why we need it                                   | Check it worked        |
| :--------------------------------------------------------- | :----------------------------------------------- | :--------------------- |
| [Git](https://git-scm.com/downloads)                       | Clone the repo, commit                           | `git --version`        |
| [Docker Desktop](https://www.docker.com/products/docker-desktop/) (Linux: Docker Engine + Compose plugin) | Runs 3 MySQL and 3 node containers | `docker --version`, `docker compose version` and `docker info` (no error) |
| [Go](https://go.dev/dl/) 1.26 or newer (`go.mod` says `go 1.26`) | `go run` for setup, loader, test runner, checks | `go version`           |
| [GitHub CLI](https://cli.github.com/) (optional)           | Labels and issues from the terminal              | `gh --version`         |
| make (optional)                                            | Shortcuts such as `make setup`; every `make` target has a `go run` or `docker compose` equivalent below | `make --version` |

- **Docker must be running.** Open Docker Desktop and wait until it says it is running. `docker info` fails when it is not.
- **Ports:** 8081, 8082, 8083 (nodes) and 3307, 3308, 3309 (MySQL) must be free.
- **Windows:** see [2.1.1 Windows Setup](#211-windows-setup). Use PowerShell. You do not need make.
- **Linux and macOS:** see [2.1.2 Linux and macOS Setup](#212-linux-and-macos-setup).

#### 2.1.1 Windows Setup

Use **PowerShell** (not Git Bash, not `cmd`) for every command in this document. Not tested here: we wrote these steps on Linux.

```powershell
winget install Git.Git
winget install Docker.DockerDesktop
winget install GoLang.Go
winget install GitHub.cli
```

Then **close and reopen PowerShell** so the new tools are on your `PATH`, and run the checks in the table above.

Docker Desktop on Windows: run it once after installing and accept the terms. It may ask you to enable WSL 2 or virtualization. Say yes and restart. If it fails to start, turn on virtualization (VT-x / SVM) in your BIOS. Leave the default settings and keep it open while you work.

Windows gotchas:

- **Line endings.** The repo has a `.gitattributes` that forces LF, so files behave the same as on macOS and Linux. If a file shows every line as changed, re-clone. A CRLF in `deploy/env/*.env` or `.env` breaks values such as `DATABASE_DSN`.
- **Redirects and quoting.** In PowerShell, quote DSNs that contain `(`, `)` or `?`, as the commands below do.
- **Optional WSL2.** If you prefer Linux tooling, WSL2 (Ubuntu) works too. Turn on Docker Desktop's WSL integration, clone inside the WSL filesystem (`~/`, not `/mnt/c/`), and follow the Linux commands.

#### 2.1.2 Linux and macOS Setup

Not tested here (the authoring machine had no Docker). Commands follow the vendors' install docs; see https://docs.docker.com/engine/install/ if one fails.

| OS | Commands |
| :- | :------- |
| **Fedora** | `sudo dnf -y install dnf-plugins-core`<br>`sudo dnf config-manager addrepo --from-repofile https://download.docker.com/linux/fedora/docker-ce.repo` (Fedora 41+; older: `--add-repo <same URL>`)<br>`sudo dnf install docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin golang make git`<br>`sudo systemctl enable --now docker`<br>`sudo usermod -aG docker $USER` then log out and in (or `newgrp docker`) |
| **Ubuntu / Debian** | Add Docker's apt repo (steps at https://docs.docker.com/engine/install/ubuntu/ or `/debian/`), then `sudo apt-get install docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin make git`, `sudo usermod -aG docker $USER`. The distro `golang-go` is often older than 1.26: install Go from https://go.dev/dl/ instead |
| **Arch** | `sudo pacman -S docker docker-compose docker-buildx go make git`, `sudo systemctl enable --now docker.service`, `sudo usermod -aG docker $USER` |
| **macOS** | `xcode-select --install` (gives git and make), `brew install --cask docker` (Docker Desktop) or `brew install colima docker docker-compose` + `colima start`, and `brew install go` |

### 2.2 First-Time Setup

```bash
git clone <repo-url> stadvdb-mco2
cd stadvdb-mco2

go run ./cmd/dev setup     # .env, containers and (if the file exists) the sample, in one go
```

Docker must be running first. The commands are the same in PowerShell, macOS and Linux. `setup` creates `.env`, starts the stack with `docker compose -f deploy/docker-compose.yml up -d --build --wait`, loads `data/sample.csv` if you have built it, and prints each node's row count. First start pulls `mysql:8.0` and can take a minute or two. See [INFRASTRUCTURE.md](./INFRASTRUCTURE.md) for what runs where.

### 2.3 The Data

The `data/` folder is gitignored, so each teammate builds their own `data/sample.csv`. The format and a DuckDB example are in [`data/README.md`](../data/README.md). It is a sample of a few hundred thousand NYC TLC rows taken from all 12 months (so both fragments are non-empty), not the full data. Once the file exists, run `go run ./cmd/loadsample` (or `go run ./cmd/dev setup` again). Loading twice is harmless.

### 2.4 Verify Your Setup

Run each check. All of them must pass.

| # | Check                | Command                                                        | Expected result                                  |
| :- | :------------------ | :------------------------------------------------------------- | :----------------------------------------------- |
| 1 | Containers healthy   | `docker compose -f deploy/docker-compose.yml ps`               | all 6 services `healthy`                         |
| 2 | Node alive           | open <http://localhost:8081/healthz> (also 8082, 8083)         | `ok`                                             |
| 3 | Node status          | open <http://localhost:8081/api/status>                        | JSON with `"up":true,"db_ok":true`               |
| 4 | Data is loaded       | open the three `/api/status` URLs                              | `row_count`: central = frag2 + frag3             |
| 5 | Crash and recover    | on a node page click **Crash**, then **Recover**               | status goes DOWN, then UP                        |
| 6 | Pre-flight passes    | `go run ./cmd/dev nuke`                                        | `Preflight OK`                                   |

### 2.5 Join the Workflow

1. Accept the GitHub org invite.
2. Read [Section 1](#1-team-workflow) of this document, and [INFRASTRUCTURE.md](./INFRASTRUCTURE.md) so you know what runs where.
3. Pick a `to-do` issue from the board, assign yourself, and move it to `in-progress`.

### 2.6 Daily Routine

```bash
git pull                                           # always start from the latest master
docker compose -f deploy/docker-compose.yml up -d  # if Docker was restarted
go run ./cmd/dev nuke                              # before every push
```

If setup does not work on your machine, that is a bug in our docs. Fix the docs in the same commit that fixes your setup.

---

## 3. Developer Guide

### Pre-Flight Checklist

Before you push to `master`, run this. It runs exactly what CI runs: `gofmt -l .` (must print nothing), `go vet`, `go build`, `go test`.

```bash
go run ./cmd/dev nuke
```

With make: `make nuke`. The individual steps are `make fmt` (`gofmt -w .`), `make vet` and `make test`.

If your change touches replication, recovery or transactions, CI cannot cover it, because it does not start Docker. Also run the full system and read the new files in `results/`:

```bash
go run ./cmd/dev setup       # (re)start the nodes and load the sample
go run ./cmd/testrunner      # make run-tests
```

**If CI fails on `master`, the person who broke it fixes it immediately.**

### Code Style and Formatting

Formatting and lint rules are enforced by tools. If a tool can fix it, do not discuss it in review.

**Go** (enforced by `gofmt` and `go vet`):

- Format with `gofmt -w .`. Check with `go vet ./...`.
- Standard library plus `github.com/go-sql-driver/mysql` only.
- Maximum 3 to 4 levels of indentation. Extract a function when logic gets deeper.

**Templates** (`internal/web/templates/`):

- Keep fragments small. One fragment, one job. Pages are server-rendered; htmx swaps fragments.
- Never load htmx from a CDN. It is vendored in `internal/web/static/` and embedded.

**Guard clauses.** Handle edge cases and errors first, and keep the happy path at the lowest indentation level:

```go
if len(rows) == 0 {
	return nil
}

return toReportRows(rows), nil
```

### Naming Conventions

- **No abbreviations.** `pickupDatetime`, not `pdt`. `node`, not `n`. (Exception: the table's column names such as `pu_location_id` are fixed by the project spec.)
- **No single-letter variables** (except `i` in short loops).
- **Units in names** when the type does not carry the unit: `holdMillis`, `timeoutSeconds`.
- **No `util.go` or `helpers.go`.** Put functions in a file named for what it does (`outbox.go`, `trip_update.go`).
- **Imports** are absolute from the module (`stadvdb-mco2/internal/db`).
- **SQL objects:** `snake_case`.

### Project Rules

- Replication, update and recovery logic is our own code. No MySQL native replication and no third-party replication tools.
- No web framework, no ORM, no logging or metrics libraries, no auth.
- The fragmentation rule lives in `internal/fragment` only (`Owner`). Do not hard-code it anywhere else.
- The fragment column (`pickup_month`) is never updated by application code. Changing it would move a row between fragments, which we do not support.
- Algorithms in `docs/` are numbered steps, not source code, because the report needs algorithms.
- When behavior changes, update `docs/DESIGN.md`, `docs/ALGORITHMS.md` and `docs/TEST-PLAN.md` in the same commit.
- Every stub keeps a `TODO` comment that says what the final behavior is. Remove the TODO when you implement it.

### Database and SQL Conventions

- **Schema lives in `migrations/`.** Every change to the database is a `.sql` file there, numbered in run order (`001_trips.sql`, `002_outbox.sql`...). One statement per file. Never change the database by hand without saving the SQL.
- **The schema must be re-runnable.** Files use `CREATE TABLE IF NOT EXISTS`. A teammate must be able to rebuild from zero with `docker compose -f deploy/docker-compose.yml down -v` and `go run ./cmd/dev setup`.
- **Parameterize queries.** Use `?` placeholders. Never build SQL with string concatenation from request input.
- **Record every test observation** in `notes/` (isolation level, what happened, which anomaly). The report is built from these notes and from `results/`.

### Writing Tests

Go tests sit next to the code (`internal/fragment/fragment_test.go`, `internal/api/api_test.go`). Name new tests so they read as a plan, using Given/When/Then:

```go
func TestGivenMonthSeven_WhenFindingOwner_ThenFrag3(t *testing.T) {
	owner, err := Owner(Row{PickupMonth: 7})

	if err != nil || owner != Frag3 {
		t.Fatalf("got %q, %v; want %q", owner, err, Frag3)
	}
}
```

- Test pure logic first. It is cheap and catches the bugs that matter.
- Do not test against the shared dev database from unit tests. Pass data in.
- **System tests** are the 12 concurrency and 4 failure cases in `cmd/testrunner`. Every case runs at least 3 times (`-runs`, default 3), is logged to `results/<YYYYMMDD-HHMMSS>.log` and `.json`, and its outcome per run is recorded in `docs/TEST-PLAN.md`. The test script goes into the report appendix.

**Adding a test case.** Everything is in `cmd/testrunner/main.go`:

1. Cases are `Case{ID, Kind, Name, Isolation, Run}` returned by `cases()`. Concurrency cases are generated by looping the scenarios over `isolationLevels`; failure cases come from the `failures` list.
2. Replace the stub `Run` function (`func(ctx context.Context, env Env) error`). `env` has the three node URLs. Return `nil` for pass, an error for fail. `errNotImplemented` is logged as `NOT_IMPLEMENTED`.
3. For a brand-new case, add an entry to the scenario or failure list, or append a `Case` in `cases()`, with a unique `ID`.
4. Add or update its row in `docs/TEST-PLAN.md`.
5. Run `go run ./cmd/testrunner` and check the new files in `results/`.

Run unit tests with `go test ./...`.

### Commit Message Standards

The project uses a lightweight version of **Conventional Commits**.

**Format:**
`<type>(<optional scope>): <description> [#qa] [refs #issue_id]`

| Type       | Use for                                          |
| :--------- | :----------------------------------------------- |
| `feat`     | A new feature                                    |
| `fix`      | A bug fix                                        |
| `chore`    | Maintenance (dependencies, tooling)              |
| `docs`     | Documentation changes                            |
| `refactor` | A change that neither fixes a bug nor adds a feature |
| `perf`     | An optimization (index, query rewrite)           |

**Flags:**

- `#qa`: Triggers the QA Handoff workflow. Must be on the first line of the message.

**Examples:**

```
feat(replication): add outbox sender #qa refs #7
fix(api): return 409 on deadlock refs #21
docs(workflow): update contributing guidelines
```

---

## 4. Academic Integrity

This is graded coursework with a strict academic-integrity policy, and every member is graded on understanding and explaining the whole project.

- **You must be able to explain every line you commit.** If you cannot explain it at the defense, it does not belong in `master`.
- **Follow the course policy on AI tools.** In MCO1 boilerplate and tooling setup was fine, while project logic and the report were written by us. Check whether the same applies this time. When in doubt, ask the instructor before, not after.
- **Record your AI use as you go** in [`AI-USAGE.md`](./AI-USAGE.md) (Member, Tool, Task, Date). The report needs a Declaration of Generative AI Usage and a Record of Contribution per member.
- **Reviewers ask "why", not only "does it run".** A review that ends with the author explaining their design is a good review.
- **Cite sources.** Copied SQL, snippets, or ideas from the web or a book get a comment with the link, and go in the report's references.

---

## 5. Directory Guide

| Directory       | What goes here                                       | Rule of thumb                                     |
| :-------------- | :--------------------------------------------------- | :------------------------------------------------ |
| `data/`         | Sample CSV                                           | Never committed (except `README.md`). Everyone builds their own |
| `migrations/`   | Numbered `.sql` files, embedded in the node binary   | Every DB change is a file here                    |
| `cmd/node/`     | Node server entrypoint                               | Role comes from env vars, never from a separate binary |
| `cmd/testrunner/` | Concurrency and failure test cases                 | Calls the JSON API only, writes `results/`        |
| `cmd/loadsample/` | One-time CSV bootstrap                             | Direct DB connections; bypasses the outbox on purpose |
| `cmd/dev/`      | `setup` and `nuke`                                   | Cross-platform replacement for shell scripts      |
| `internal/`     | `config`, `db`, `fragment`, `replication`, `recovery`, `txn`, `api`, `web` | `fragment` is the only place that knows the fragmentation rule |
| `deploy/`       | Compose file, Dockerfile, per-node env examples      | Dev passwords only                                |
| `results/`      | Logs written by `testrunner`                         | Gitignored except `.gitkeep`                      |
| `report/`       | Technical report sources                             | Built PDFs are gitignored                         |
| `notes/`        | Test observations, meeting notes, decisions          | Write it down while it is fresh                   |
| `docs/`         | Team documentation                                   | Update with the change that makes it stale        |

`.env` (copied from `.env.example`) is gitignored. `deploy/env/*.env` and `.env.example` are committed on purpose and hold the dev password `mco2pass` only; never put a real password in them.

---

## 6. Ownership

The owner answers questions about the area and reviews changes to it. Fill in the Owner column.

| Area | Owner | Files |
| :--- | :---- | :---- |
| Replication | TBD | `internal/replication/`, `migrations/002_outbox.sql`, `docs/ALGORITHMS.md` (section A) |
| Recovery | TBD | `internal/recovery/`, `docs/ALGORITHMS.md` (section B) |
| Concurrency tests / testrunner | TBD | `cmd/testrunner/`, `internal/txn/`, `docs/TEST-PLAN.md` |
| Web UI | TBD | `internal/web/`, `internal/api/` |
| Deployment | TBD | `deploy/`, `Makefile`, `docs/INFRASTRUCTURE.md` |
| Report and slides | TBD | `report/` |
