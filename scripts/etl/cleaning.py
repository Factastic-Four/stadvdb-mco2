import sys

import pandas as pd
import pyarrow.parquet as pq


def check_columns(path, spec):
    available = pq.read_schema(path).names
    missing = [name for name in spec.read_columns if name not in available]
    if missing:
        sys.exit(f"error: {path} has no column {', '.join(missing)}")


def read_month(path, spec):
    check_columns(path, spec)
    return pd.read_parquet(path, columns=list(spec.read_columns))


def clean_month(df, spec):
    for rule in spec.rules:
        df = rule(df, spec)
    return df
