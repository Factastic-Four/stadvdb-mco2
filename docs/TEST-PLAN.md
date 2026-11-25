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
| C2-RU | Read + write | READ UNCOMMITTED | Readers served by Central may see the uncommitted update or delete. frag2 reads its own copy. No half-applied row. All nodes agree after commit | PASS: Central and frag3 saw the uncommitted change, frag2 the old row | PASS: Central and frag3 saw the uncommitted change, frag2 the old row | PASS: Central and frag3 saw the uncommitted change, frag2 the old row | PASS, 3 of 3 on 2026-11-25 (flag mode) |
| C2-RC | Read + write | READ COMMITTED | No dirty read. Readers see the old row without waiting. All nodes agree after commit | PASS: all three readers saw the old row without waiting | PASS: all three readers saw the old row without waiting | PASS: all three readers saw the old row without waiting | PASS, 3 of 3 on 2026-11-25 (flag mode) |
| C2-RR | Read + write | REPEATABLE READ | No dirty read. Readers see the old row without waiting. All nodes agree after commit | PASS: all three readers saw the old row without waiting | PASS: all three readers saw the old row without waiting | PASS: all three readers saw the old row without waiting | PASS, 3 of 3 on 2026-11-25 (flag mode) |
| C2-SER | Read + write | SERIALIZABLE | No dirty read. Readers served by Central wait for the commit. frag2 reads its own copy at once. All nodes agree after commit | PASS: Central and frag3 waited about 2 s, then saw the committed result; frag2 saw the old row | PASS: Central and frag3 waited about 2 s, then saw the committed result; frag2 saw the old row | PASS: Central and frag3 waited about 2 s, then saw the committed result; frag2 saw the old row | PASS, 3 of 3 on 2026-11-25 (flag mode) |
| C3-RU | Write + write | READ UNCOMMITTED | TODO | | | | |
| C3-RC | Write + write | READ COMMITTED | TODO | | | | |
| C3-RR | Write + write | REPEATABLE READ | TODO | | | | |
| C3-SER | Write + write | SERIALIZABLE | TODO | | | | |

## Repeatable read cases (C.13 step 2: one reader reads twice, a writer commits in between)

| ID | Scenario | Isolation level | Expected | Run 1 | Run 2 | Run 3 | Outcome |
|---|---|---|---|---|---|---|---|
| C2R-RU | Read twice around a write | READ UNCOMMITTED | The two reads may differ. The writer does not wait | PASS: reads differed (fare 10 then 41.5); writer did not wait | PASS: reads differed (fare 10 then 41.5); writer did not wait | PASS: reads differed (fare 10 then 41.5); writer did not wait | PASS, 3 of 3 on 2026-11-25 (flag mode) |
| C2R-RC | Read twice around a write | READ COMMITTED | The two reads may differ. The writer does not wait | PASS: reads differed (fare 10 then 41.5); writer did not wait | PASS: reads differed (fare 10 then 41.5); writer did not wait | PASS: reads differed (fare 10 then 41.5); writer did not wait | PASS, 3 of 3 on 2026-11-25 (flag mode) |
| C2R-RR | Read twice around a write | REPEATABLE READ | The two reads are equal although the writer commits in between | PASS: reads equal (fare 10 twice); writer committed in between without waiting | PASS: reads equal (fare 10 twice); writer committed in between without waiting | PASS: reads equal (fare 10 twice); writer committed in between without waiting | PASS, 3 of 3 on 2026-11-25 (flag mode) |
| C2R-SER | Read twice around a write | SERIALIZABLE | The two reads are equal. The writer waits for the reader | PASS: reads equal (fare 10 twice); writer waited about 2 s | PASS: reads equal (fare 10 twice); writer waited about 2 s | PASS: reads equal (fare 10 twice); writer waited about 2 s | PASS, 3 of 3 on 2026-11-25 (flag mode) |

## Failure cases

| ID | Case | Expected | Run 1 | Run 2 | Run 3 | Outcome |
|---|---|---|---|---|---|---|
| F1 | Write to central fails while replicating from Node 2/3 | TODO | | | | |
| F2 | Central recovers and applies missed writes | TODO | | | | |
| F3 | Write to Node 2/3 fails while replicating from central | TODO | | | | |
| F4 | Node 2/3 recovers and applies missed writes | TODO | | | | |
| F5 | Node stops right after a commit | TODO | | | | |
| F6 | The same change is delivered twice | TODO | | | | |
| F7 | The receiver cannot apply while a row is locked | TODO | | | | |
| F8 | Central down: write forwarded to the owner | TODO | | | | |
| F9 | Global crash: all three nodes stop during concurrent writes, then restart (B.4 test 8) | Every outbox row is delivered, no committed write is lost, no insert is applied twice and versions match. Limit: only the nodes stop; MySQL keeps running | Central first: PASS (flag), PASS (docker) | Fragments first: PASS (flag), PASS (docker) | All at once: PASS (flag), PASS (docker) | PASS, 6 of 6 on 2026-11-25. Rows written equal acknowledged inserts: flag 52, docker 60 |

## Lock ablation cases

| ID | Case | Expected | Run 1 | Run 2 | Run 3 | Outcome |
|---|---|---|---|---|---|---|
| A1-RC | Two updates, lock on and off, READ COMMITTED | TODO | | | | |
| A1-RR | Two updates, lock on and off, REPEATABLE READ | TODO | | | | |
| A2-RC | Two fare deltas, lock on and off, READ COMMITTED | TODO | | | | |
| A2-RR | Two fare deltas, lock on and off, REPEATABLE READ | TODO | | | | |
