import csv
import json
from pathlib import Path
from statistics import mean

ROOT = Path(__file__).resolve().parent.parent
SOURCES = [f"20261125-{t}.json" for t in ("195541", "205915", "211248", "213442", "204824")]
OUT = ROOT / "results-summary"

COLUMNS = {
    "case_id": "case_id",
    "kind": "kind",
    "name": "name",
    "isolation": "level",
    "run": "run",
    "started": "started",
    "outcome": "outcome",
    "duration_ms": "duration_ms",
    "duration": "duration_text",
    "deadlocks": "deadlocks",
    "lock_timeouts": "lock_timeouts",
    "converged": "converged",
    "tps_all": "tps_total",
    "tps_writes": "tps_writes",
    "reads": "reads",
    "writes": "writes",
    "errors_1213": "mysql_1213_errors",
    "errors_1205": "mysql_1205_errors",
    "total_409": "http_409_responses",
    "other_errors": "other_errors",
    "pending_at_stop": "pending_at_stop",
    "drain_ms": "drain_ms",
    "values_seen": "values_seen",
    "final_values": "final_values",
    "versions_by_node": "versions_by_node",
    "notes": "notes",
}


def text(value):
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, list):
        return " | ".join(map(text, value))
    if isinstance(value, dict):
        parts = []
        for key, item in value.items():
            if isinstance(item, dict):
                parts += [f"{key}:{k}={v}" for k, v in item.items()]
            else:
                parts.append(f"{key}={item}")
        return "; ".join(parts)
    return "" if value is None else value


def load():
    runs = []
    for source in SOURCES:
        with open(ROOT / "results" / source, encoding="utf-8") as file:
            runs += [{**run, "source_file": source} for run in json.load(file)]
    return runs


def stats(prefix, values):
    return {
        f"{prefix}_{label}": f"{fn(values):.2f}" if values else ""
        for label, fn in (("mean", mean), ("min", min), ("max", max))
    }


def summarize(runs):
    groups = {}
    for run in runs:
        groups.setdefault(run["case_id"], []).append(run)
    rows = []
    for case_id, group in groups.items():
        case = case_id.split("-")[0]
        tps = [r["tps_all"] for r in group if "tps_all" in r] if case in ("V1", "V1L") else []
        rows.append({
            "case": case,
            "level": group[0]["isolation"],
            "runs": len(group),
            "passes": sum(r["outcome"] == "PASS" for r in group),
            **stats("duration_s", [r["duration_ms"] / 1000 for r in group]),
            **stats("tps", tps),
            "deadlocks": sum(r["deadlocks"] for r in group),
            "lock_timeouts": sum(r["lock_timeouts"] for r in group),
            "converged": text(all(r["converged"] for r in group)),
        })
    return rows


def write(name, columns, rows):
    with open(OUT / name, "w", newline="", encoding="utf-8") as file:
        writer = csv.DictWriter(file, columns, restval="", lineterminator="\n")
        writer.writeheader()
        writer.writerows(rows)
    print(f"{OUT.name}/{name}: {len(rows)} rows")


def main():
    runs = load()
    found = dict.fromkeys(key for run in runs for key in run if key != "source_file")
    keys = [k for k in COLUMNS if k in found] + [k for k in found if k not in COLUMNS]
    columns = [COLUMNS.get(k, k) for k in keys] + ["source_file"]
    all_rows = [
        {**{COLUMNS.get(k, k): text(run[k]) for k in keys if k in run},
         "source_file": run["source_file"]}
        for run in runs
    ]
    summary = summarize(runs)
    OUT.mkdir(exist_ok=True)
    write("all-runs.csv", columns, all_rows)
    write("summary.csv", list(summary[0]), summary)


if __name__ == "__main__":
    main()
