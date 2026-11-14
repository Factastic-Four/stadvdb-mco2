import argparse
import os
import sys

import duckdb

YEAR = 2025
YELLOW = 1
GREEN = 2
YELLOW_PICKUP_COLUMN = "tpep_pickup_datetime"
GREEN_PICKUP_COLUMN = "lpep_pickup_datetime"
LOCATION_COLUMN = "PULocationID"
FARE_COLUMN = "fare_amount"
DEFAULT_YELLOW = "data/clean/yellow_taxi.csv"
DEFAULT_GREEN = "data/clean/green_taxi.csv"
DEFAULT_OUTPUT = "data/sample.csv"
MASK = 4294967295
MIX_MULTIPLIER = 73244475
MIX_ROUNDS = 4
SEED_ROUND = 1


def quote_identifier(name):
    return '"' + name.replace('"', '""') + '"'


def quote_literal(text):
    return "'" + text.replace("'", "''") + "'"


def read_csv_sql(path):
    return f"read_csv({quote_literal(path)}, header = true, all_varchar = true)"


def source_columns(pickup_column):
    return [pickup_column, LOCATION_COLUMN, FARE_COLUMN]


def csv_header(con, path):
    rows = con.execute(f"DESCRIBE SELECT * FROM {read_csv_sql(path)}").fetchall()
    return [row[0] for row in rows]


def missing_columns(header, wanted):
    lowered = [name.lower() for name in header]
    return [name for name in wanted if name.lower() not in lowered]


def null_counts(con, path, columns):
    parts = [f"count(*) - count({quote_identifier(name)})" for name in columns]
    row = con.execute(f"SELECT {', '.join(parts)} FROM {read_csv_sql(path)}").fetchone()
    return dict(zip(columns, row))


def inspect_file(con, path, pickup_column):
    header = csv_header(con, path)
    print(f"{path}: header {','.join(header)}")
    missing = missing_columns(header, source_columns(pickup_column))
    if missing:
        sys.exit(f"error: {path} has no column {', '.join(missing)}")
    for name, nulls in null_counts(con, path, source_columns(pickup_column)).items():
        print(f"  {name}: {nulls} null")


def valid_rows_sql(path, pickup_column):
    pickup = quote_identifier(pickup_column)
    location = quote_identifier(LOCATION_COLUMN)
    fare = quote_identifier(FARE_COLUMN)
    return f"""
        SELECT source_order, pickup, pu_location_id, fare_amount
        FROM (
            SELECT source_order,
                   TRY_CAST({pickup} AS TIMESTAMP) AS pickup,
                   TRY_CAST(TRY_CAST({location} AS DOUBLE) AS INTEGER) AS pu_location_id,
                   TRY_CAST({fare} AS DECIMAL(10, 2)) AS fare_amount
            FROM (SELECT row_number() OVER () AS source_order, *
                  FROM {read_csv_sql(path)})
        )
        WHERE pickup IS NOT NULL
          AND pu_location_id IS NOT NULL
          AND fare_amount IS NOT NULL
          AND year(pickup) = {YEAR}
    """


def mix_expression(value):
    return f"((xor({value}, {value} >> 16) * {MIX_MULTIPLIER}) & {MASK})"


def key_input(round_number, seed):
    if round_number == SEED_ROUND:
        return f"xor(sample_key, {seed & MASK})"
    return "sample_key"


def keyed_rows_sql(valid_sql, seed):
    stage = f"SELECT *, source_order AS sample_key FROM ({valid_sql})"
    for round_number in range(MIX_ROUNDS):
        mixed = mix_expression(key_input(round_number, seed))
        stage = f"SELECT * EXCLUDE (sample_key), {mixed} AS sample_key FROM ({stage})"
    return stage


def sample_taxi_type(con, path, pickup_column, taxi_type, wanted, seed):
    valid_sql = valid_rows_sql(path, pickup_column)
    available = con.execute(f"SELECT count(*) FROM ({valid_sql})").fetchone()[0]
    taken = min(wanted, available)
    if taken < wanted:
        print(f"warning: {path} has {available} usable rows, wanted {wanted}", file=sys.stderr)
    query = f"""
        SELECT {taxi_type} AS taxi_type, source_order, pickup, pu_location_id, fare_amount
        FROM ({keyed_rows_sql(valid_sql, seed)})
        ORDER BY sample_key, source_order
        LIMIT {taken}
    """
    return query, taken


def write_sample(con, queries, output):
    union = " UNION ALL ".join(f"SELECT * FROM ({query})" for query in queries)
    con.execute(f"""
        COPY (
            SELECT row_number() OVER (ORDER BY pickup, taxi_type, source_order) AS trip_id,
                   taxi_type,
                   strftime(pickup, '%Y-%m-%d %H:%M:%S') AS pickup_datetime,
                   pu_location_id,
                   CAST(fare_amount AS VARCHAR) AS fare_amount
            FROM ({union})
            ORDER BY trip_id
        ) TO {quote_literal(output)} (FORMAT csv, HEADER true)
    """)


def build_sample(args):
    green_rows = round(args.rows * args.green_share)
    yellow_rows = args.rows - green_rows
    con = duckdb.connect()
    con.execute("SET threads = 1")
    inspect_file(con, args.yellow_input, YELLOW_PICKUP_COLUMN)
    inspect_file(con, args.green_input, GREEN_PICKUP_COLUMN)
    yellow, yellow_taken = sample_taxi_type(
        con, args.yellow_input, YELLOW_PICKUP_COLUMN, YELLOW, yellow_rows, args.seed)
    green, green_taken = sample_taxi_type(
        con, args.green_input, GREEN_PICKUP_COLUMN, GREEN, green_rows, args.seed)
    os.makedirs(os.path.dirname(args.output) or ".", exist_ok=True)
    write_sample(con, [yellow, green], args.output)
    con.close()
    return yellow_taken, green_taken


def build_parser():
    parser = argparse.ArgumentParser(description="Build the sample CSV from the cleaned CSVs")
    parser.add_argument("--yellow-input", default=DEFAULT_YELLOW)
    parser.add_argument("--green-input", default=DEFAULT_GREEN)
    parser.add_argument("--output", default=DEFAULT_OUTPUT)
    parser.add_argument("--rows", type=int, default=300000)
    parser.add_argument("--green-share", type=float, default=0.2)
    parser.add_argument("--seed", type=int, default=42)
    return parser


def validate_args(parser, args):
    for path in (args.yellow_input, args.green_input):
        if not os.path.isfile(path):
            parser.error(f"input file not found: {path}")
    if args.rows <= 0:
        parser.error("--rows must be a positive integer")
    if not 0 <= args.green_share <= 1:
        parser.error("--green-share must be between 0 and 1")


def parse_args(argv=None):
    parser = build_parser()
    args = parser.parse_args(argv)
    validate_args(parser, args)
    return args


def main(argv=None):
    args = parse_args(argv)
    yellow_taken, green_taken = build_sample(args)
    print(f"wrote {args.output}: {yellow_taken} yellow + {green_taken} green rows")


if __name__ == "__main__":
    main()
