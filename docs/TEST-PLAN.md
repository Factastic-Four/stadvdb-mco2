###### Setup as of 10-19-26

---

# Test plan

Each case runs at least 3 times; testrunner logs go to `results/`.

## Concurrency cases (3 scenarios x 4 isolation levels)

| ID | Scenario | Isolation level | Expected | Run 1 | Run 2 | Run 3 | Outcome |
|---|---|---|---|---|---|---|---|
| C1-RU | Concurrent reads | READ UNCOMMITTED | TODO | | | | |
| C1-RC | Concurrent reads | READ COMMITTED | TODO | | | | |
| C1-RR | Concurrent reads | REPEATABLE READ | TODO | | | | |
| C1-SER | Concurrent reads | SERIALIZABLE | TODO | | | | |
| C2-RU | Read + write | READ UNCOMMITTED | TODO | | | | |
| C2-RC | Read + write | READ COMMITTED | TODO | | | | |
| C2-RR | Read + write | REPEATABLE READ | TODO | | | | |
| C2-SER | Read + write | SERIALIZABLE | TODO | | | | |
| C3-RU | Write + write | READ UNCOMMITTED | TODO | | | | |
| C3-RC | Write + write | READ COMMITTED | TODO | | | | |
| C3-RR | Write + write | REPEATABLE READ | TODO | | | | |
| C3-SER | Write + write | SERIALIZABLE | TODO | | | | |

## Failure cases

| ID | Case | Expected | Run 1 | Run 2 | Run 3 | Outcome |
|---|---|---|---|---|---|---|
| F1 | Write to central fails while replicating from Node 2/3 | TODO | | | | |
| F2 | Central recovers and applies missed writes | TODO | | | | |
| F3 | Write to Node 2/3 fails while replicating from central | TODO | | | | |
| F4 | Node 2/3 recovers and applies missed writes | TODO | | | | |
| F9 | Global crash: all three nodes stop during concurrent writes, then restart (B.4 test 8) | Every outbox row is delivered, no committed write is lost, no insert is applied twice and versions match. Limit: only the nodes stop; MySQL keeps running | Central first: PASS (flag), PASS (docker) | Fragments first: PASS (flag), PASS (docker) | All at once: PASS (flag), PASS (docker) | PASS, 6 of 6 on 2026-11-25. Rows written equal acknowledged inserts: flag 52, docker 60 |
