import argparse
import csv
import datetime
import re
import sys
from pathlib import Path
from xml.sax.saxutils import escape

from pypdf import PdfReader
from reportlab.lib import colors
from reportlab.lib.pagesizes import A4
from reportlab.lib.styles import ParagraphStyle
from reportlab.lib.units import mm
from reportlab.platypus import (
    CondPageBreak,
    KeepTogether,
    PageBreak,
    Paragraph,
    SimpleDocTemplate,
    Spacer,
    Table,
    TableStyle,
)

ROOT = Path(__file__).resolve().parent.parent
PLAN = ROOT / "docs" / "TEST-PLAN.md"
FINAL = ROOT / "results" / "final"
LOAD_SOURCE = ROOT / "cmd" / "testrunner" / "cases_load.go"
FARE_STEP = re.search(r"\bloadFareStep\s*=\s*([\d.]+)", LOAD_SOURCE.read_text()).group(1)
COURSE = "STADVDB MCO2: Distributed Database and Transaction Management"
RUNS = (1, 2, 3)
EXPECTED_COUNTS = {"cloud": 16, "laptop": 21}
COMMITS = {
    "cloud": "3a10dc2",
    "laptop": "f168028 plus the harness fix, committed as f58f6ce",
}
PASSES = {
    "cloud": "The final pass on the cloud servers. Cases C1, C2, C3 and F1 to F4. "
    "Logs are in results/final/cloud/, one log per run; each shows run=1 inside.",
    "laptop": "The final pass on a laptop. Cases C2R, V1, V1L, F5 to F9, A1 and A2. "
    "Logs are in results/final/laptop/; runs of one case may share a log. V1 and V1L have "
    "one log per run, each showing run=1 inside.",
}
CASE_ID = re.compile(r"^(C2R|C[123]|V1L|V1|A[12]|F[1-9])(-(RU|RC|RR|SER))?$")
VERDICT = re.compile(r"\b(PASS|FAIL)\b[:,] ")
LEVELS = {
    "RU": "READ UNCOMMITTED",
    "RC": "READ COMMITTED",
    "RR": "REPEATABLE READ",
    "SER": "SERIALIZABLE",
}

FRESH = "Insert a new month 3 trip through central; wait until central and frag2 agree."
CONVERGE = "Wait for the outboxes to empty and check that the copies of the written trips agree."
STOPPED = "In flag mode a stopped node is flagged down and its MySQL keeps running."

CENTRAL_OUTAGE = [
    "Insert one trip owned by frag2 and one owned by frag3; wait for replication.",
    f"Stop central. {STOPPED}",
    "Start a steady stream of inserts and updates on frag2 and frag3.",
    "On each fragment, also insert one trip and update its first trip.",
    "Check twice, 3 s apart, that each fragment holds its rows for central as PENDING.",
    "Restart central and stop the streams.",
    "Wait for the outboxes to empty, then check every row written and that the copies agree.",
]
FRAGMENT_OUTAGE = [
    "Insert one trip owned by frag2; wait for replication.",
    f"Stop frag2. {STOPPED}",
    "Start a steady stream of inserts and updates on central and frag3.",
    "On central, also insert a trip in each of frag2's months and update the first trip.",
    "Check twice, 3 s apart, that central holds its rows for frag2 as PENDING.",
    "Restart frag2 and stop the streams.",
    "Wait for the outboxes to empty, then check every row written and that the copies agree.",
]


def load_steps(lock):
    return [
        "Insert six hot trips (months 1, 3, 5, 7, 9 and 11); wait for replication.",
        "Run 12 clients spread over the 3 nodes for 20 s, alternating reads and "
        f"fare_delta = {FARE_STEP} writes with lock={lock}.",
        "Count the PENDING rows when the load stops, then wait up to 120 s for them to drain.",
        "Check that the copies of the hot trips match and record the lost updates.",
    ]


def ablation_steps(first, second):
    return [
        "With the row lock on, " + FRESH[0].lower() + FRESH[1:],
        f"Send two writes to that trip on central at once, each held for 2 s, retry=false: "
        f"{first} and {second}.",
        "Wait for the outboxes to empty, check that the copies agree and record any lost update.",
        "Repeat with the row lock off, on a new trip.",
        CONVERGE,
    ]


def single_source(text, where=None):
    return (text, where)


CASES = {
    "C1": {
        "purpose": single_source(
            "Several readers read the same trip at the same time. No reader may block another."
        ),
        "steps": [
            FRESH + " Do this before each of the next three steps.",
            "Send two reads of the trip to central at once, each held for 2 s.",
            "Hold a 2 s read on central and, 250 ms later, send an immediate read.",
            "Read the trip through central, frag2 and frag3 at once, each held for 2 s.",
            CONVERGE,
        ],
        "source": "cmd/testrunner/cases_c1.go",
    },
    "C2": {
        "purpose": single_source(
            "One writer on Central holds its transaction open while a reader on every node reads "
            "the same trip, first with an update and then with a delete.",
            "cmd/testrunner/cases_c2.go",
        ),
        "steps": [
            "Insert two new month 3 trips through central; wait for replication.",
            "On central, update the first trip (fare 41.5, pickup location 177) and hold for 3 s.",
            "After 1 s, read the trip through central, frag2 and frag3.",
            "Wait for replication and read it again through every node.",
            "Repeat on the second trip with a delete instead of an update.",
            CONVERGE,
        ],
        "source": "cmd/testrunner/cases_c2.go",
    },
    "C3": {
        "purpose": single_source(
            "Run update + update and update + soft delete. Run C3 across nodes (central and a "
            "fragment on the same trip) and record which write survives.",
            "docs/ALGORITHMS.md C.13",
        ),
        "steps": [
            "Each of the next four steps uses its own new month 3 trip.",
            "Send two updates (fare 21.5 and 33.25) to central at once, each held for 2 s.",
            "Send an update and a delete to central at once, each held for 2 s.",
            "Send one update to central and one to frag2 at once, each held for 2 s.",
            "Send two updates to central at once, each held for 8 s; one must end with 1205.",
            "After each step wait for replication and check the result on both copies.",
            CONVERGE,
        ],
        "source": "cmd/testrunner/cases_c3.go",
    },
    "C2R": {
        "purpose": single_source(
            "A reader on Central reads a row twice in one transaction, and a writer on Central "
            "updates the row during the hold in between.",
            "cmd/testrunner/cases_c2_repeat.go, ALGORITHMS C.13 step 2",
        ),
        "steps": [
            FRESH,
            "On central, read the trip twice in one transaction with a 3 s hold between.",
            "After 1 s, update the trip on central (fare 41.5, pickup location 177), no hold.",
            "Compare the two reads and note whether the writer waited.",
            "Wait for replication and read the new row through every node.",
            CONVERGE,
        ],
        "source": "cmd/testrunner/cases_c2_repeat.go",
    },
    "V1": {
        "purpose": single_source(
            "Many clients read and update the same few trips with the row lock on; the copies "
            "must still match afterwards, and any lost update is recorded."
        ),
        "steps": load_steps("true"),
        "source": "cmd/testrunner/cases_load.go",
    },
    "V1L": {
        "purpose": single_source(
            "The same load runs with the row lock off, to record how many updates are lost while "
            "the copies must still match afterwards."
        ),
        "steps": load_steps("false"),
        "source": "cmd/testrunner/cases_load.go",
    },
    "F1": {
        "purpose": single_source(
            "Node 2 or 3 to Central fails: the node already committed the write. The outbox row "
            "for Central stays PENDING and the sender retries.",
            "docs/ALGORITHMS.md B.1 case 1",
        ),
        "steps": CENTRAL_OUTAGE,
        "source": "cmd/testrunner/cases_failure.go",
    },
    "F2": {
        "purpose": single_source(
            "Central returns after missed writes: the senders of Node 2 and Node 3 deliver their "
            "PENDING rows to Central, and Central applies them with the conflict rule.",
            "docs/ALGORITHMS.md B.1 case 2",
        ),
        "steps": CENTRAL_OUTAGE,
        "source": "cmd/testrunner/cases_failure.go",
    },
    "F3": {
        "purpose": single_source(
            "Central to Node 2 or 3 fails: Central keeps accepting writes, and the row for the "
            "node stays PENDING.",
            "docs/ALGORITHMS.md B.1 case 3",
        ),
        "steps": FRAGMENT_OUTAGE,
        "source": "cmd/testrunner/cases_failure.go",
    },
    "F4": {
        "purpose": single_source(
            "Node 2 or 3 returns after missed writes: Central's sender delivers the PENDING rows "
            "held for the node, and the node's own sender flushes its rows for Central.",
            "docs/ALGORITHMS.md B.1 case 4",
        ),
        "steps": FRAGMENT_OUTAGE,
        "source": "cmd/testrunner/cases_failure.go",
    },
    "F5": {
        "purpose": single_source(
            "Stop a node right after a write commits. After restart, the row and its outbox row "
            "must both exist, and the change must be delivered.",
            "docs/ALGORITHMS.md B.4 test 3",
        ),
        "steps": [
            FRESH,
            "Stop central, then update the trip's fare to 44.5 on frag2.",
            f"Stop and restart frag2 right after the commit answer. {STOPPED}",
            "Check in frag2's database that the row and its PENDING outbox row both exist.",
            "Restart central; check that the change is delivered and the outbox row is SENT.",
            CONVERGE,
        ],
        "source": "cmd/testrunner/cases_failure.go",
    },
    "F6": {
        "purpose": single_source(
            "Send the same change twice. The second copy must be skipped and answered 200, with "
            "no second conflict log row.",
            "docs/ALGORITHMS.md B.4 test 4",
        ),
        "steps": [
            FRESH,
            "Update its fare to 44.5 on frag2 and wait until it is delivered.",
            "Send the delivered change to central twice more; expect no conflict row.",
            "Change the fare in that message but keep its version; send it twice.",
            "Check that exactly one conflict row exists and central's row is unchanged.",
            CONVERGE,
        ],
        "source": "cmd/testrunner/cases_failure.go",
    },
    "F7": {
        "purpose": single_source(
            "Make the receiver's transaction fail while it applies a change by holding a lock on "
            "the row. Run it with Central as the receiver and with a node as the receiver.",
            "docs/ALGORITHMS.md B.4 test 7",
        ),
        "steps": [
            FRESH,
            "Lock the trip's row (SELECT ... FOR UPDATE) in central's database.",
            "Update the trip on frag2 and wait for at least two delivery attempts.",
            "Check that the outbox row is PENDING and central's row is unchanged.",
            "Release the lock; check one delivery, one version step and no conflict row.",
            "Repeat on a new trip from central to frag2, with the lock in frag2's database.",
            CONVERGE,
        ],
        "source": "cmd/testrunner/cases_failure.go",
    },
    "F8": {
        "purpose": single_source(
            "Stop Central. Write on Node 2 a trip owned by Node 3. The change must commit on "
            "Node 3 with a PENDING outbox row, and arrive after Central restarts.",
            "docs/ALGORITHMS.md B.4 test 10",
        ),
        "steps": [
            "Insert a new month 9 trip (owned by frag3); wait for replication.",
            f"Stop central. {STOPPED}",
            "Update the trip's fare to 44.5 through frag2.",
            "Check that it ran on frag3 with a PENDING outbox row there and none on frag2.",
            "Restart central; check that the change is delivered and the outbox row is SENT.",
            CONVERGE,
        ],
        "source": "cmd/testrunner/cases_failure.go",
    },
    "F9": {
        "purpose": single_source(
            "Create PENDING rows in the outboxes, then stop all three nodes. Restart them in a "
            "different order in each run. All outboxes must empty and all copies must match.",
            "docs/ALGORITHMS.md B.4 test 8",
        ),
        "steps": [
            "Run one writer per node that inserts a trip, then updates it, repeatedly.",
            "After each node acknowledges at least 3 writes, stop one node; 1 s later stop the "
            f"other two. {STOPPED}",
            "Check that at least one replication_log row is PENDING.",
            "Restart. Run 1: central, frag2, frag3. Run 2: frag2, frag3, central. Run 3: all at "
            "once. Stopped first in runs 1 to 3: frag2, central, frag3.",
            "Wait until every replication_log row is SENT.",
            "Check that no acknowledged write is lost, no insert is duplicated and copies agree.",
        ],
        "source": "cmd/testrunner/cases_global.go",
    },
    "A1": {
        "purpose": single_source(
            "Lock ablation: two updates to different columns, with and without the lock. Record "
            "whether an update is lost.",
            "docs/ALGORITHMS.md C.13 step 7",
        ),
        "steps": ablation_steps("fare 21.5", "pickup location 200"),
        "source": "cmd/testrunner/cases_ablation.go",
    },
    "A2": {
        "purpose": single_source(
            "Lock ablation: two fare_delta updates, with and without the lock. Record whether an "
            "update is lost.",
            "docs/ALGORITHMS.md C.13 step 7",
        ),
        "steps": ablation_steps("fare_delta 5", "fare_delta 7"),
        "source": "cmd/testrunner/cases_ablation.go",
    },
}


def plan_cases():
    cases, header = [], None
    for line in PLAN.read_text(encoding="utf-8").splitlines():
        if not line.startswith("|"):
            continue
        cells = [cell.strip() for cell in line.strip().strip("|").split("|")]
        if cells[0] == "ID":
            header = cells
        elif header and CASE_ID.match(cells[0]):
            cases.append(dict(zip(header, cells, strict=True)))
    return cases


def csv_runs():
    runs = {}
    for env in EXPECTED_COUNTS:
        with open(FINAL / env / "all-runs.csv", newline="", encoding="utf-8") as handle:
            for row in csv.DictReader(handle):
                case = runs.setdefault(row["case_id"], {"env": env, "runs": {}})
                number = int(row["run"])
                if case["env"] != env or number in case["runs"]:
                    sys.exit(f"duplicate run {number} of {row['case_id']}")
                case["runs"][number] = row
    return runs


def merged_cases():
    plan, runs = plan_cases(), csv_runs()
    ids = [case["ID"] for case in plan]
    if len(ids) != len(set(ids)) or set(ids) != set(runs):
        sys.exit("case IDs differ between TEST-PLAN.md and the all-runs.csv files")
    cases = []
    for planned in plan:
        case_id = planned["ID"]
        found = runs[case_id]
        if set(found["runs"]) != set(RUNS):
            sys.exit(f"{case_id} does not have runs 1 to 3")
        family, _, level = case_id.partition("-")
        results = []
        for number in RUNS:
            row, text = found["runs"][number], planned[f"Run {number}"]
            verdict = VERDICT.search(text)
            if not verdict or verdict.group(1) != row["outcome"]:
                sys.exit(f"{case_id} run {number}: TEST-PLAN.md and the CSV disagree")
            results.append(
                {
                    "run": number,
                    "outcome": row["outcome"],
                    "detail": VERDICT.sub("", text, count=1),
                    "log": Path(row["source_file"]).with_suffix(".log").name,
                    "date": row["started"][:10],
                    "started": row["started"][:19],
                }
            )
        cases.append(
            {
                "id": case_id,
                "family": family,
                "name": planned.get("Scenario") or planned.get("Case"),
                "level": LEVELS.get(level, "READ COMMITTED (node default)"),
                "expected": planned["Expected"],
                "env": found["env"],
                "results": results,
            }
        )
    return cases


def style(name, size, **extra):
    options = {"fontName": "Helvetica", "fontSize": size, "leading": size * 1.25} | extra
    return ParagraphStyle(name, **options)


TITLE = style("title", 17, fontName="Helvetica-Bold", spaceAfter=4)
HEADING = style("heading", 10.5, fontName="Helvetica-Bold", spaceAfter=3)
BODY = style("body", 8.5, spaceAfter=2)
SMALL = style("small", 7.5)
MONO = style("mono", 7, fontName="Courier")
STEP = style("step", 8.5, leftIndent=12, firstLineIndent=-10)

GRID = [
    ("GRID", (0, 0), (-1, -1), 0.4, colors.grey),
    ("BACKGROUND", (0, 0), (-1, 0), colors.HexColor("#e8e8e8")),
    ("FONTNAME", (0, 0), (-1, 0), "Helvetica-Bold"),
    ("VALIGN", (0, 0), (-1, -1), "TOP"),
]


def para(text, kind=BODY):
    return Paragraph(escape(text), kind)


def labelled(label, text, kind=BODY):
    return Paragraph(f"<b>{label}:</b> {escape(text)}", kind)


def passes_of(case):
    return sum(result["outcome"] == "PASS" for result in case["results"])


def front_page(cases, team, date):
    tested = sorted({result["date"] for case in cases for result in case["results"]})
    story = [
        para("Test script", TITLE),
        labelled("Team", team),
        labelled("Course", COURSE),
        labelled("Date", f"{date} (tests run on {', '.join(tested)})"),
    ]
    for env, text in PASSES.items():
        story.append(labelled(f"{env.capitalize()} pass, commit {COMMITS[env]}", text))
    story.append(labelled("Mode", STOPPED + " MySQL crash recovery is not tested."))
    rows = [["Case", "Pass", "Runs", "Passes"]]
    rows += [[c["id"], c["env"], len(c["results"]), passes_of(c)] for c in cases]
    runs = sum(len(c["results"]) for c in cases)
    rows.append([f"Total: {len(cases)} cases", "", runs, sum(map(passes_of, cases))])
    table = Table(rows, colWidths=[110, 60, 40, 40], rowHeights=11.5)
    table.setStyle(
        TableStyle(
            GRID
            + [
                ("FONTSIZE", (0, 0), (-1, -1), 7.5),
                ("TOPPADDING", (0, 0), (-1, -1), 1),
                ("BOTTOMPADDING", (0, 0), (-1, -1), 2),
                ("FONTNAME", (0, -1), (-1, -1), "Helvetica-Bold"),
            ]
        )
    )
    return story + [Spacer(1, 6), table, PageBreak()]


def entry(case):
    info = CASES[case["family"]]
    purpose, where = info["purpose"]
    rows = [["Run", "Result", "Log file"]]
    for result in case["results"]:
        rows.append(
            [
                para(f"Run {result['run']}: {result['outcome']}", SMALL),
                para(result["detail"], SMALL),
                para(result["log"], MONO),
            ]
        )
    table = Table(rows, colWidths=[56, 300, 155])
    table.setStyle(TableStyle(GRID + [("FONTSIZE", (0, 0), (-1, 0), 7.5)]))
    steps = [para(f"{n}. {step}", STEP) for n, step in enumerate(info["steps"], 1)]
    return KeepTogether(
        [
            para(f"Case {case['id']}: {case['name']}", HEADING),
            labelled("Label", f"{case['env']}, commit {COMMITS[case['env']]}"),
            labelled("Isolation level", case["level"]),
            labelled("Purpose", f"{purpose} [{where}]" if where else purpose),
            para(f"Steps [{info['source']}]:"),
            *steps,
            labelled("Expected result", case["expected"]),
            Spacer(1, 2),
            table,
            Spacer(1, 12),
        ]
    )


def footer(canvas, document):
    canvas.setFont("Helvetica", 7)
    canvas.drawCentredString(A4[0] / 2, 9 * mm, f"Page {document.page}")


def build(path, cases, team, date):
    path.parent.mkdir(exist_ok=True)
    document = SimpleDocTemplate(
        str(path),
        pagesize=A4,
        leftMargin=14 * mm,
        rightMargin=14 * mm,
        topMargin=12 * mm,
        bottomMargin=14 * mm,
        title=path.stem,
        author=team,
    )
    story = front_page(cases, team, date)
    for case in cases:
        story += [CondPageBreak(60 * mm), entry(case)]
    document.build(story, onFirstPage=footer, onLaterPages=footer)


def log_records(path, case_id, started, outcome):
    line = re.compile(rf"^{re.escape(started)}\S*\s+{re.escape(case_id)}\s.*\b{outcome}\b")
    return any(line.search(text) for text in path.read_text(encoding="utf-8").splitlines())


def check(path, cases):
    pages = [page.extract_text() for page in PdfReader(path).pages]
    text = "\n".join(re.sub(r"(?m)^Page \d+$", "", page) for page in pages)
    parts = re.split(r"(?m)^Case ([A-Z0-9]+(?:-[A-Z]+)?):", text)
    entries = list(zip(parts[1::2], parts[2::2]))
    found = [case_id for case_id, _ in entries]
    labels = [re.search(r"Label: (cloud|laptop), commit", body) for _, body in entries]
    counts = {env: sum(bool(m) and m.group(1) == env for m in labels) for env in EXPECTED_COUNTS}
    bad_runs, bad_logs, bad_lines, names = [], [], [], set()
    started = {(c["id"], str(r["run"])): r["started"] for c in cases for r in c["results"]}
    for (case_id, body), label in zip(entries, labels):
        runs = re.findall(r"Run ([123]): (PASS|FAIL)", body)
        logs = re.findall(r"[\w-]+\.log\b", body)
        if [int(number) for number, _ in runs] != list(RUNS) or len(logs) != len(RUNS):
            bad_runs.append(case_id)
            continue
        for (number, outcome), name in zip(runs, logs):
            log = FINAL / (label.group(1) if label else "") / name
            names.add(log)
            if not log.is_file():
                bad_logs.append(f"{case_id}: {name}")
            elif not log_records(log, case_id, started[case_id, number], outcome):
                bad_lines.append(f"{case_id} run {number}: {name}")
    results = [
        ("37 entries", len(entries) == 37, f"found {len(entries)}"),
        ("TEST-PLAN.md order", found == [c["id"] for c in cases], f"{len(found)} IDs"),
        ("16 cloud, 21 laptop", counts == EXPECTED_COUNTS, str(counts)),
        ("every case shows 3 runs", not bad_runs, f"bad: {bad_runs}"),
        ("every log name exists", bool(names) and not bad_logs, f"{len(names)} files {bad_logs}"),
        ("every log records that run", not bad_lines, f"bad: {bad_lines}"),
    ]
    for name, passed, detail in results:
        print(f"{'OK  ' if passed else 'FAIL'} {name} ({detail})")
    return all(passed for _, passed, _ in results)


def main():
    parser = argparse.ArgumentParser(description="Build the MCO2 test script PDF.")
    parser.add_argument("--group", default="N", help="group number used in the file name")
    parser.add_argument("--team", help="team name shown after the group number on the front page")
    parser.add_argument("--date", default=datetime.date.today().isoformat())
    args = parser.parse_args()
    if not re.fullmatch(r"\w+", args.group):
        parser.error("--group must be letters or digits")
    path = ROOT / "build" / f"STADVDB-MCO2-Group{args.group}-Test.pdf"
    cases = merged_cases()
    team = f"Group {args.group}" + (f" ({args.team})" if args.team else "")
    build(path, cases, team, args.date)
    print(f"wrote {path.relative_to(ROOT)} ({len(PdfReader(path).pages)} pages)")
    sys.exit(0 if check(path, cases) else 1)


if __name__ == "__main__":
    main()
