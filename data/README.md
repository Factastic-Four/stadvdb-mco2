# Sample data

`data/sample.csv` and `data/clean/` are gitignored. The sample comes from our cleaned MCO1
NYC TLC data for 2025, yellow and green taxis combined, as one table.

## Expected CSV format

Header, exactly in this order:

    trip_id,taxi_type,pickup_datetime,pu_location_id,fare_amount

- `trip_id`: running number from 1, assigned after sorting by pickup time.
- `taxi_type`: 1 = yellow, 2 = green (our own coding).
- `pickup_datetime`: `YYYY-MM-DD HH:MM:SS`, always in 2025.
- `pu_location_id`: pickup zone id.
- `fare_amount`: always 2 decimals.
- No column may be empty.

## Step 1: build the two cleaned CSV files

One command downloads the public NYC TLC 2025 parquet files and cleans them. No other repo is
needed. Run these from the repo root (needs [uv](https://docs.astral.sh/uv/)):

    uv sync --project scripts
    uv run --project scripts python scripts/etl/build_clean.py

It writes:

    data/raw/{yellow,green}/       downloaded parquet files (skipped if already there)
    data/clean/yellow_taxi.csv     columns: tpep_pickup_datetime,PULocationID,fare_amount
    data/clean/green_taxi.csv      columns: lpep_pickup_datetime,PULocationID,fare_amount

The full run downloads about 1 GB and takes about 5 minutes. It prints rows read, kept and
dropped for every color and month, and the total against the 44.7 million trips we expect.

Options: `--colors yellow|green|both` (default both), `--months 1-12` (for example `3` or
`1-2`), `--raw-dir` (default `data/raw`) and `--clean-dir` (default `data/clean`).

Quick test run, one month of both colors (about 20 seconds):

    uv run --project scripts python scripts/etl/build_clean.py --months 1

The cleaning rules (which rows are dropped or fixed) are ported from our MCO1 pipeline, the
`stadvdb-mco1` repo (`scripts/etl/`), and give the same surviving rows. Columns that only
fed derived values there (totals, labels, zone joins) are not rebuilt.

## Step 2: build the sample

    uv run --project scripts python scripts/build_sample.py

Options: `--yellow-input`, `--green-input`, `--output` (default `data/sample.csv`), `--rows`
(default 300000), `--green-share` (default 0.2) and `--seed` (default 42).

The script prints each input file's header and the null count of its source columns, drops rows
with a null source value or a pickup outside 2025, then takes a seeded random sample. The same
seed gives a byte-identical file on every machine. If a taxi type has fewer usable rows than
asked for, it takes them all and prints a warning.

Tests (from the repo root):

    uv run --project scripts python -m unittest discover -s scripts
    uv run --project scripts python -m unittest discover -s scripts/etl

## Step 3: load and check

    go run ./cmd/dev setup      # or: go run ./cmd/loadsample
    go run ./cmd/dev stats      # rows per month, per taxi type and per fragment

The table schema changed in Phase 1b. If your databases were created earlier, rebuild them:

    docker compose -f deploy/docker-compose.yml down -v
    go run ./cmd/dev setup
