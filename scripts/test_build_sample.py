import contextlib
import io
import os
import tempfile
import unittest

import build_sample

HEADER = "trip_id,taxi_type,pickup_datetime,pu_location_id,fare_amount"


def write_csv(path, pickup_column, rows):
    lines = [f"VendorID,{pickup_column},PULocationID,fare_amount"]
    lines += [f"1,{pickup},{location},{fare}" for pickup, location, fare in rows]
    with open(path, "w", newline="") as handle:
        handle.write("\n".join(lines) + "\n")


def good_rows(count, month=1):
    return [(f"2025-{month:02d}-{1 + n % 28:02d} 08:{n % 60:02d}:00", 1 + n, f"{5 + n}.5")
            for n in range(count)]


class BuildSampleTest(unittest.TestCase):
    def setUp(self):
        self.folder = tempfile.TemporaryDirectory()
        self.addCleanup(self.folder.cleanup)
        self.yellow = os.path.join(self.folder.name, "yellow.csv")
        self.green = os.path.join(self.folder.name, "green.csv")
        self.output = os.path.join(self.folder.name, "out", "sample.csv")
        write_csv(self.yellow, "tpep_pickup_datetime", good_rows(60) + good_rows(40, 8))
        write_csv(self.green, "lpep_pickup_datetime", good_rows(30, 3) + good_rows(30, 11))

    def run_build(self, *extra, output=None):
        argv = ["--yellow-input", self.yellow, "--green-input", self.green,
                "--output", output or self.output, *extra]
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            build_sample.main(argv)
        with open(output or self.output, newline="") as handle:
            return handle.read().splitlines()

    def test_header_is_exact(self):
        self.assertEqual(self.run_build("--rows", "20")[0], HEADER)

    def test_same_seed_gives_identical_bytes(self):
        first = self.run_build("--rows", "40", "--seed", "7")
        second_path = os.path.join(self.folder.name, "second.csv")
        second = self.run_build("--rows", "40", "--seed", "7", output=second_path)
        self.assertEqual(first, second)

    def test_different_seed_changes_the_sample(self):
        first = self.run_build("--rows", "40", "--seed", "1")
        second_path = os.path.join(self.folder.name, "second.csv")
        second = self.run_build("--rows", "40", "--seed", "2", output=second_path)
        self.assertNotEqual(first, second)

    def test_trip_ids_run_from_one_and_pickups_are_sorted(self):
        rows = [line.split(",") for line in self.run_build("--rows", "40")[1:]]
        self.assertEqual([int(row[0]) for row in rows], list(range(1, 41)))
        pickups = [row[2] for row in rows]
        self.assertEqual(pickups, sorted(pickups))

    def test_green_share_is_respected(self):
        lines = self.run_build("--rows", "50", "--green-share", "0.2")
        rows = [line.split(",") for line in lines[1:]]
        types = [row[1] for row in rows]
        self.assertEqual(types.count("2"), 10)
        self.assertEqual(types.count("1"), 40)
        self.assertEqual(set(types), {"1", "2"})

    def test_null_rows_are_dropped(self):
        rows = good_rows(5) + [("", 3, "9.5"), ("2025-02-01 01:00:00", "", "9.5"),
                               ("2025-02-01 01:00:00", 3, "")]
        write_csv(self.yellow, "tpep_pickup_datetime", rows)
        lines = self.run_build("--rows", "100", "--green-share", "0")
        self.assertEqual(len(lines) - 1, 5)

    def test_rows_outside_2025_are_dropped(self):
        rows = good_rows(4) + [("2024-12-31 23:59:59", 3, "9.5"), ("2026-01-01 00:00:00", 3, "9.5")]
        write_csv(self.yellow, "tpep_pickup_datetime", rows)
        lines = self.run_build("--rows", "100", "--green-share", "0")
        self.assertEqual(len(lines) - 1, 4)
        self.assertTrue(all(line.split(",")[2].startswith("2025") for line in lines[1:]))

    def test_fare_has_two_decimals_and_time_format(self):
        row = self.run_build("--rows", "10")[1].split(",")
        self.assertRegex(row[2], r"^2025-\d\d-\d\d \d\d:\d\d:\d\d$")
        self.assertRegex(row[4], r"^-?\d+\.\d\d$")

    def test_short_input_takes_everything_and_warns(self):
        write_csv(self.green, "lpep_pickup_datetime", good_rows(3))
        lines = self.run_build("--rows", "50", "--green-share", "0.2")
        types = [line.split(",")[1] for line in lines[1:]]
        self.assertEqual(types.count("2"), 3)


class ArgumentChecksTest(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.yellow = os.path.join(folder.name, "yellow.csv")
        self.green = os.path.join(folder.name, "green.csv")
        write_csv(self.yellow, "tpep_pickup_datetime", good_rows(3))
        write_csv(self.green, "lpep_pickup_datetime", good_rows(3))

    def rejects(self, *extra):
        argv = ["--yellow-input", self.yellow, "--green-input", self.green, *extra]
        with contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
            build_sample.parse_args(argv)

    def test_bad_arguments_exit(self):
        self.rejects("--rows", "0")
        self.rejects("--rows", "-5")
        self.rejects("--green-share", "1.5")
        self.rejects("--green-share", "-0.1")
        self.rejects("--seed", "abc")
        self.rejects("--yellow-input", "missing.csv")

    def test_good_arguments_pass(self):
        argv = ["--yellow-input", self.yellow, "--green-input", self.green]
        args = build_sample.parse_args(argv)
        self.assertEqual((args.rows, args.green_share, args.seed), (300000, 0.2, 42))


if __name__ == "__main__":
    unittest.main()
