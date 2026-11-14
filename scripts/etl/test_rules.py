import unittest

import pandas as pd

import rules
import specs

PICKUP = "tpep_pickup_datetime"
DROPOFF = "tpep_dropoff_datetime"


def times(*pairs):
    return pd.DataFrame({
        PICKUP: pd.to_datetime([pair[0] for pair in pairs]),
        DROPOFF: pd.to_datetime([pair[1] for pair in pairs]),
    })


class RuleTest(unittest.TestCase):
    def test_pickup_before_dropoff_drops_equal_reversed_and_null(self):
        df = times(
            ("2025-01-01 10:00", "2025-01-01 10:30"),
            ("2025-01-01 10:00", "2025-01-01 10:00"),
            ("2025-01-01 11:00", "2025-01-01 10:00"),
            ("2025-01-01 12:00", None),
        )
        kept = rules.pickup_before_dropoff(df, specs.YELLOW)
        self.assertEqual(len(kept), 1)

    def test_pickup_in_2025_drops_other_years(self):
        df = times(
            ("2024-12-31 23:59", "2025-01-01 00:10"),
            ("2025-06-01 08:00", "2025-06-01 08:10"),
            ("2026-01-01 00:00", "2026-01-01 00:10"),
        )
        kept = rules.pickup_in_2025(df, specs.YELLOW)
        self.assertEqual(list(kept[PICKUP].dt.year), [2025])

    def test_drop_duplicate_trips_drops_every_copy(self):
        df = times(
            ("2025-01-01 10:00", "2025-01-01 10:30"),
            ("2025-01-01 10:00", "2025-01-01 10:30"),
            ("2025-01-01 10:00", "2025-01-01 10:31"),
        )
        kept = rules.drop_duplicate_trips(df, specs.YELLOW)
        self.assertEqual(len(kept), 1)
        self.assertEqual(str(kept[DROPOFF].iloc[0]), "2025-01-01 10:31:00")

    def test_positive_fare_and_extra(self):
        df = pd.DataFrame({
            "fare_amount": [10.0, 0.0, -5.0, 10.0, 10.0, None],
            "extra": [0.0, 1.0, 1.0, -0.5, None, 1.0],
        })
        kept = rules.positive_fare_and_extra(df, specs.YELLOW)
        self.assertEqual(len(kept), 1)

    def test_positive_total_amount(self):
        df = pd.DataFrame({"total_amount": [5.0, 0.0, -1.0, None]})
        self.assertEqual(len(rules.positive_total_amount(df, specs.GREEN)), 1)

    def test_fill_null_passengers_with_one_keeps_the_row(self):
        df = pd.DataFrame({"passenger_count": [None, 2.0, 0.0]})
        filled = rules.fill_null_passengers_with_one(df, specs.YELLOW)
        self.assertEqual(list(filled["passenger_count"]), [1.0, 2.0, 0.0])

    def test_drop_null_passengers(self):
        df = pd.DataFrame({"passenger_count": [None, 2.0, 0.0]})
        self.assertEqual(len(rules.drop_null_passengers(df, specs.GREEN)), 2)

    def test_positive_passengers_drops_zero(self):
        df = pd.DataFrame({"passenger_count": [0.0, 1.0, 3.0]})
        self.assertEqual(len(rules.positive_passengers(df, specs.YELLOW)), 2)

    def test_drop_null_cbd_fee(self):
        df = pd.DataFrame({"cbd_congestion_fee": [0.75, None, 0.0]})
        self.assertEqual(len(rules.drop_null_cbd_fee(df, specs.GREEN)), 2)


if __name__ == "__main__":
    unittest.main()
