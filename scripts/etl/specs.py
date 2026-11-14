from dataclasses import dataclass

import rules

LOCATION_COLUMN = "PULocationID"
FARE_COLUMN = "fare_amount"
SHARED_READ_COLUMNS = (LOCATION_COLUMN, FARE_COLUMN, "passenger_count")


@dataclass(frozen=True)
class TaxiSpec:
    color: str
    pickup_column: str
    dropoff_column: str
    read_columns: tuple
    rules: tuple

    @property
    def output_columns(self):
        return [self.pickup_column, LOCATION_COLUMN, FARE_COLUMN]


def build_spec(color, pickup_column, dropoff_column, extra_columns, spec_rules):
    read_columns = (pickup_column, dropoff_column) + SHARED_READ_COLUMNS + extra_columns
    return TaxiSpec(color, pickup_column, dropoff_column, read_columns, tuple(spec_rules))


YELLOW = build_spec(
    "yellow",
    "tpep_pickup_datetime",
    "tpep_dropoff_datetime",
    ("extra",),
    [
        rules.pickup_before_dropoff,
        rules.pickup_in_2025,
        rules.drop_duplicate_trips,
        rules.positive_fare_and_extra,
        rules.fill_null_passengers_with_one,
        rules.positive_passengers,
    ],
)

GREEN = build_spec(
    "green",
    "lpep_pickup_datetime",
    "lpep_dropoff_datetime",
    ("total_amount", "cbd_congestion_fee"),
    [
        rules.drop_duplicate_trips,
        rules.positive_total_amount,
        rules.drop_null_passengers,
        rules.positive_passengers,
        rules.pickup_before_dropoff,
        rules.pickup_in_2025,
        rules.drop_null_cbd_fee,
    ],
)

SPECS = {"yellow": YELLOW, "green": GREEN}
