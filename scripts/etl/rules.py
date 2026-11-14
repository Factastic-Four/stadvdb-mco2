YEAR = 2025


def pickup_before_dropoff(df, spec):
    return df[df[spec.pickup_column] < df[spec.dropoff_column]]


def pickup_in_2025(df, spec):
    return df[df[spec.pickup_column].dt.year == YEAR]


def drop_duplicate_trips(df, spec):
    return df.drop_duplicates(subset=[spec.pickup_column, spec.dropoff_column], keep=False)


def positive_fare_and_extra(df, spec):
    return df[(df["fare_amount"] > 0) & (df["extra"] >= 0)]


def positive_total_amount(df, spec):
    return df[df["total_amount"] > 0]


def fill_null_passengers_with_one(df, spec):
    return df.assign(passenger_count=df["passenger_count"].fillna(1))


def drop_null_passengers(df, spec):
    return df[df["passenger_count"].notnull()]


def positive_passengers(df, spec):
    return df[df["passenger_count"] > 0]


def drop_null_cbd_fee(df, spec):
    return df[df["cbd_congestion_fee"].notnull()]
