from pathlib import Path

import pandas as pd


def part_path(final_path):
    final_path = Path(final_path)
    return final_path.with_name(final_path.name + ".part")


def start_output(final_path, columns):
    target = part_path(final_path)
    target.parent.mkdir(parents=True, exist_ok=True)
    pd.DataFrame(columns=columns).to_csv(target, index=False)


def append_rows(final_path, df, columns):
    df[columns].to_csv(part_path(final_path), mode="a", header=False, index=False)


def finish_output(final_path):
    part_path(final_path).replace(final_path)
