import argparse
import contextlib
import io
import os
import tempfile
import unittest

import pandas as pd
import requests
from unittest import mock

import build_clean
import cleaning
import download
import specs


def yellow_frame(rows):
    return pd.DataFrame(rows, columns=[
        "tpep_pickup_datetime", "tpep_dropoff_datetime", "PULocationID",
        "fare_amount", "passenger_count", "extra",
    ]).astype({
        "tpep_pickup_datetime": "datetime64[us]",
        "tpep_dropoff_datetime": "datetime64[us]",
    })


def green_frame(rows):
    return pd.DataFrame(rows, columns=[
        "lpep_pickup_datetime", "lpep_dropoff_datetime", "PULocationID",
        "fare_amount", "passenger_count", "total_amount", "cbd_congestion_fee",
    ]).astype({
        "lpep_pickup_datetime": "datetime64[us]",
        "lpep_dropoff_datetime": "datetime64[us]",
    })


class CleanMonthTest(unittest.TestCase):
    def test_yellow_keeps_only_good_rows(self):
        df = yellow_frame([
            ("2025-01-01 10:00", "2025-01-01 10:30", 1, 10.0, 1.0, 0.5),
            ("2025-01-02 10:00", "2025-01-02 10:30", 2, 10.0, None, 0.5),
            ("2025-01-03 10:00", "2025-01-03 10:30", 3, 10.0, 0.0, 0.5),
            ("2025-01-04 10:00", "2025-01-04 10:30", 4, -1.0, 1.0, 0.5),
            ("2024-12-31 10:00", "2024-12-31 10:30", 5, 10.0, 1.0, 0.5),
        ])
        kept = cleaning.clean_month(df, specs.YELLOW)
        self.assertEqual(list(kept["PULocationID"]), [1, 2])

    def test_yellow_dedupes_after_the_time_and_year_rules(self):
        df = yellow_frame([
            ("2025-01-01 10:00", "2025-01-01 10:30", 1, 10.0, 1.0, 0.0),
            ("2024-12-31 10:00", "2024-12-31 10:30", 2, 10.0, 1.0, 0.0),
            ("2024-12-31 10:00", "2024-12-31 10:30", 3, 10.0, 1.0, 0.0),
        ])
        kept = cleaning.clean_month(df, specs.YELLOW)
        self.assertEqual(list(kept["PULocationID"]), [1])

    def test_green_keeps_only_good_rows(self):
        df = green_frame([
            ("2025-01-01 10:00", "2025-01-01 10:30", 1, 10.0, 1.0, 12.0, 0.75),
            ("2025-01-02 10:00", "2025-01-02 10:30", 2, 10.0, None, 12.0, 0.75),
            ("2025-01-03 10:00", "2025-01-03 10:30", 3, 10.0, 1.0, 0.0, 0.75),
            ("2025-01-04 10:00", "2025-01-04 10:30", 4, 10.0, 1.0, 12.0, None),
            ("2025-01-05 10:00", "2025-01-05 10:30", 5, 10.0, 2.0, 12.0, 0.0),
        ])
        kept = cleaning.clean_month(df, specs.GREEN)
        self.assertEqual(list(kept["PULocationID"]), [1, 5])

    def test_green_dedupes_before_the_other_rules(self):
        df = green_frame([
            ("2025-01-01 10:00", "2025-01-01 10:30", 1, 10.0, 1.0, 12.0, 0.75),
            ("2025-01-01 10:00", "2025-01-01 10:30", 2, 10.0, 1.0, 0.0, 0.75),
            ("2025-01-02 10:00", "2025-01-02 10:30", 3, 10.0, 1.0, 12.0, 0.75),
        ])
        kept = cleaning.clean_month(df, specs.GREEN)
        self.assertEqual(list(kept["PULocationID"]), [3])


class OutputTest(unittest.TestCase):
    def test_output_has_only_expected_columns_and_one_header(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        raw_dir = os.path.join(folder.name, "raw")
        clean_dir = os.path.join(folder.name, "clean")
        month_file = os.path.join(raw_dir, "yellow")
        os.makedirs(month_file)
        for month in (1, 2):
            frame = yellow_frame([
                (f"2025-{month:02d}-01 10:00", f"2025-{month:02d}-01 10:30", month, 9.5, 1.0, 0.0),
            ])
            frame.to_parquet(os.path.join(month_file, f"yellow_tripdata_2025-{month:02d}.parquet"))
        with contextlib.redirect_stdout(io.StringIO()):
            build_clean.main(["--colors", "yellow", "--months", "1-2",
                              "--raw-dir", raw_dir, "--clean-dir", clean_dir])
        with open(os.path.join(clean_dir, "yellow_taxi.csv")) as handle:
            lines = handle.read().splitlines()
        self.assertEqual(lines[0], "tpep_pickup_datetime,PULocationID,fare_amount")
        self.assertEqual(sum(line.startswith("tpep_pickup") for line in lines), 1)
        self.assertEqual(len(lines), 3)
        self.assertFalse(os.path.exists(os.path.join(clean_dir, "yellow_taxi.csv.part")))


class MissingDownloadTest(unittest.TestCase):
    def test_nothing_is_cleaned_when_a_download_fails(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        clean_dir = os.path.join(folder.name, "clean")
        failing = requests.ConnectionError("offline")
        with mock.patch.object(download.requests, "get", side_effect=failing):
            with contextlib.redirect_stdout(io.StringIO()), self.assertRaises(SystemExit):
                build_clean.main(["--colors", "green", "--months", "1",
                                  "--raw-dir", folder.name, "--clean-dir", clean_dir])
        self.assertFalse(os.path.exists(clean_dir))


class ArgumentTest(unittest.TestCase):
    def test_parse_months(self):
        self.assertEqual(build_clean.parse_months("3"), [3])
        self.assertEqual(build_clean.parse_months("1-2"), [1, 2])
        self.assertEqual(len(build_clean.parse_months("1-12")), 12)

    def test_bad_months_are_rejected(self):
        for text in ("0", "13", "5-2", "a", "1-", "1-13", ""):
            with self.assertRaises(Exception, msg=text):
                build_clean.parse_months(text)

    def test_parse_workers(self):
        self.assertEqual(build_clean.parse_workers("1"), 1)
        self.assertEqual(build_clean.parse_workers("8"), 8)

    def test_bad_workers_are_rejected_with_a_clear_message(self):
        for text in ("0", "9", "-1", "a", "2.5", ""):
            with self.assertRaises(argparse.ArgumentTypeError, msg=text) as caught:
                build_clean.parse_workers(text)
            self.assertIn("integer from 1 to 8", str(caught.exception))

    def test_bad_workers_exit_from_the_command_line(self):
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            build_clean.main(["--workers", "9"])

    def test_bad_colors_exit(self):
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            build_clean.main(["--colors", "blue"])

    def test_defaults(self):
        args = build_clean.build_parser().parse_args([])
        self.assertEqual((args.colors, args.raw_dir, args.clean_dir),
                         ("both", "data/raw", "data/clean"))
        self.assertEqual(len(args.months), 12)
        self.assertEqual(args.workers, 4)


if __name__ == "__main__":
    unittest.main()
