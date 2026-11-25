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

## Load cases (V1: 12 clients, 20 s, 6 hot trips, half reads, half fare_delta writes)

| ID | Scenario | Isolation level | Expected | Run 1 | Run 2 | Run 3 | Outcome |
|---|---|---|---|---|---|---|---|
| V1-RU | Mixed load, row lock | READ UNCOMMITTED | Copies match after the drain. Lost updates are recorded, not failed | PASS: 1095 tx/s (547 writes/s), 1213 0, 1205 0, pending 5664, drain 8.7 s, lost 3650/10970 | PASS: 682 tx/s (341 writes/s), 1213 0, 1205 0, pending 3662, drain 32.6 s, lost 2161/6818 | PASS: 335 tx/s (168 writes/s), 1213 0, 1205 0, pending 1816, drain 4.2 s, lost 1075/3353 | PASS, 3 of 3 on 2026-11-25. Mean 704 tx/s; runs vary too much to rank levels |
| V1-RC | Mixed load, row lock | READ COMMITTED | Copies match after the drain. Lost updates are recorded, not failed | PASS: 381 tx/s (190 writes/s), 1213 0, 1205 0, pending 2115, drain 5.2 s, lost 1222/3812 | PASS: 518 tx/s (259 writes/s), 1213 0, 1205 0, pending 2805, drain 7.0 s, lost 1681/5180 | PASS: 422 tx/s (211 writes/s), 1213 0, 1205 0, pending 2303, drain 7.6 s, lost 1340/4224 | PASS, 3 of 3 on 2026-11-25. Mean 440 tx/s; runs vary too much to rank levels |
| V1-RR | Mixed load, row lock | REPEATABLE READ | Copies match after the drain. Lost updates are recorded, not failed | PASS: 564 tx/s (282 writes/s), 1213 0, 1205 0, pending 2988, drain 9.9 s, lost 1872/5643 | PASS: 433 tx/s (217 writes/s), 1213 0, 1205 0, pending 2343, drain 6.7 s, lost 1411/4335 | PASS: 570 tx/s (285 writes/s), 1213 0, 1205 0, pending 3039, drain 7.3 s, lost 1835/5702 | PASS, 3 of 3 on 2026-11-25. Mean 522 tx/s; runs vary too much to rank levels |
| V1-SER | Mixed load, row lock | SERIALIZABLE | Copies match after the drain. Lost updates are recorded, not failed | PASS: 513 tx/s (257 writes/s), 1213 0, 1205 0, pending 2524, drain 6.8 s, lost 1628/5134 | PASS: 447 tx/s (223 writes/s), 1213 0, 1205 0, pending 2162, drain 4.9 s, lost 1437/4469 | PASS: 551 tx/s (275 writes/s), 1213 0, 1205 0, pending 2732, drain 4.3 s, lost 1771/5512 | PASS, 3 of 3 on 2026-11-25. Mean 504 tx/s; runs vary too much to rank levels |
| V1L-RU | Mixed load, lock=false | READ UNCOMMITTED | Copies match after the drain. Lost updates are expected and recorded | PASS: 526 tx/s (263 writes/s), 1213 0, 1205 0, pending 2807, drain 6.4 s, lost 2138/5264 | PASS: 445 tx/s (223 writes/s), 1213 0, 1205 0, pending 2312, drain 6.3 s, lost 1809/4457 | PASS: 515 tx/s (258 writes/s), 1213 0, 1205 0, pending 2775, drain 7.9 s, lost 2106/5161 | PASS, 3 of 3 on 2026-11-25. Mean 495 tx/s; runs vary too much to rank levels |
| V1L-RC | Mixed load, lock=false | READ COMMITTED | Copies match after the drain. Lost updates are expected and recorded | PASS: 555 tx/s (277 writes/s), 1213 0, 1205 0, pending 2985, drain 6.6 s, lost 3003/5548 | PASS: 239 tx/s (119 writes/s), 1213 0, 1205 0, pending 1279, drain 11.9 s, lost 1356/2390 | PASS: 252 tx/s (126 writes/s), 1213 0, 1205 0, pending 1252, drain 6.0 s, lost 1437/2524 | PASS, 3 of 3 on 2026-11-25. Mean 348 tx/s; runs vary too much to rank levels |
| V1L-RR | Mixed load, lock=false | REPEATABLE READ | Copies match after the drain. Lost updates are expected and recorded | PASS: 273 tx/s (136 writes/s), 1213 0, 1205 0, pending 1339, drain 10.0 s, lost 1572/2731 | PASS: 359 tx/s (179 writes/s), 1213 0, 1205 0, pending 1848, drain 8.6 s, lost 1995/3591 | PASS: 318 tx/s (159 writes/s), 1213 0, 1205 0, pending 1623, drain 8.4 s, lost 1733/3184 | PASS, 3 of 3 on 2026-11-25. Mean 317 tx/s; runs vary too much to rank levels |
| V1L-SER | Mixed load, lock=false | SERIALIZABLE | Copies match after the drain. Lost updates are expected and recorded | PASS: 281 tx/s (135 writes/s), 1213 209, 1205 0, pending 1731, drain 23.6 s, lost 972/2706 | PASS: 408 tx/s (197 writes/s), 1213 289, 1205 0, pending 2631, drain 16.6 s, lost 1441/3937 | PASS: 266 tx/s (128 writes/s), 1213 210, 1205 0, pending 1669, drain 7.5 s, lost 929/2612 | PASS, 3 of 3 on 2026-11-25. Mean 318 tx/s; runs vary too much to rank levels |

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
