import argparse
import re
from pathlib import Path

import cleaning
import download
import output
import specs

EXPECTED_TOTAL = 44_700_000
FIRST_MONTH = 1
LAST_MONTH = 12
MONTH_PATTERN = re.compile(r"(\d{1,2})(?:-(\d{1,2}))?")
COLOR_CHOICES = ["yellow", "green", "both"]
MIN_WORKERS = 1
MAX_WORKERS = 8
DEFAULT_WORKERS = 4


def parse_months(text):
    match = MONTH_PATTERN.fullmatch(text)
    if match is None:
        raise argparse.ArgumentTypeError(f"months must look like 3 or 1-12, got {text!r}")
    first = int(match.group(1))
    last = int(match.group(2) or first)
    if not FIRST_MONTH <= first <= last <= LAST_MONTH:
        raise argparse.ArgumentTypeError(f"months must be inside 1-12 and in order, got {text!r}")
    return list(range(first, last + 1))


def parse_workers(text):
    message = f"workers must be an integer from {MIN_WORKERS} to {MAX_WORKERS}, got {text!r}"
    try:
        workers = int(text)
    except ValueError:
        raise argparse.ArgumentTypeError(message) from None
    if not MIN_WORKERS <= workers <= MAX_WORKERS:
        raise argparse.ArgumentTypeError(message)
    return workers


def build_parser():
    parser = argparse.ArgumentParser(description="Download and clean the 2025 TLC files")
    parser.add_argument("--colors", choices=COLOR_CHOICES, default="both")
    parser.add_argument("--months", type=parse_months, default=parse_months("1-12"))
    parser.add_argument("--workers", type=parse_workers, default=DEFAULT_WORKERS)
    parser.add_argument("--raw-dir", default="data/raw")
    parser.add_argument("--clean-dir", default="data/clean")
    return parser


def selected_specs(colors):
    if colors == "both":
        return [specs.YELLOW, specs.GREEN]
    return [specs.SPECS[colors]]


def clean_path(clean_dir, spec):
    return Path(clean_dir) / f"{spec.color}_taxi.csv"


def process_month(spec, month, raw_dir, final_path):
    raw_file = download.raw_path(raw_dir, spec.color, month)
    df = cleaning.read_month(raw_file, spec)
    cleaned = cleaning.clean_month(df, spec)
    output.append_rows(final_path, cleaned, spec.output_columns)
    print(
        f"{spec.color} {month:02d}: read {len(df):,}, kept {len(cleaned):,}, "
        f"dropped {len(df) - len(cleaned):,}"
    )
    return len(cleaned)


def process_color(spec, months, raw_dir, clean_dir):
    final_path = clean_path(clean_dir, spec)
    output.start_output(final_path, spec.output_columns)
    kept = 0
    for month in months:
        kept += process_month(spec, month, raw_dir, final_path)
    output.finish_output(final_path)
    print(f"{spec.color} total kept: {kept:,} rows in {final_path}")
    return kept


def is_full_run(args):
    return args.colors == "both" and args.months == list(range(FIRST_MONTH, LAST_MONTH + 1))


def report_total(args, total):
    if not is_full_run(args):
        print(f"partial run: {total:,} rows kept, comparison with MCO1 skipped")
        return
    share = total / EXPECTED_TOTAL * 100
    print(f"all kept: {total:,} rows, {share:.2f}% of the {EXPECTED_TOTAL:,} expected")


def main(argv=None):
    args = build_parser().parse_args(argv)
    chosen = selected_specs(args.colors)
    jobs = [(spec.color, month) for spec in chosen for month in args.months]
    download.fetch_all(args.raw_dir, jobs, args.workers)
    total = 0
    for spec in chosen:
        total += process_color(spec, args.months, args.raw_dir, args.clean_dir)
    report_total(args, total)


if __name__ == "__main__":
    main()
