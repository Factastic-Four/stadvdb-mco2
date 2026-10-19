# Sample data

`data/sample.csv` is gitignored. Produce it from the NYC TLC trip records
(https://www.nyc.gov/site/tlc/about/tlc-trip-record-data.page), a few hundred thousand
rows, sampled across **all 12 months** so both fragments are non-empty.

## Expected CSV format

Header, exactly in this order:

    trip_id,taxi_type,pickup_datetime,dropoff_datetime,pu_location_id,do_location_id,passenger_count,trip_distance,fare_amount,tip_amount,total_amount

- `trip_id`: unique integer you generate (TLC data has no id), e.g. a running row number.
- `taxi_type`: 1 = yellow, 2 = green (our own coding).
- datetimes: `YYYY-MM-DD HH:MM:SS`.
- `passenger_count`, `trip_distance`, `fare_amount`, `tip_amount`, `total_amount` may be empty (NULL).

## Producing it (example with DuckDB, yellow taxi, one parquet file per month)

```sql
COPY (
  SELECT row_number() OVER () AS trip_id, 1 AS taxi_type,
         strftime(tpep_pickup_datetime, '%Y-%m-%d %H:%M:%S') AS pickup_datetime,
         strftime(tpep_dropoff_datetime, '%Y-%m-%d %H:%M:%S') AS dropoff_datetime,
         PULocationID AS pu_location_id, DOLocationID AS do_location_id,
         passenger_count, trip_distance, fare_amount, tip_amount, total_amount
  FROM read_parquet('yellow_tripdata_2023-*.parquet')
  WHERE year(tpep_pickup_datetime) = 2023
  USING SAMPLE 300000 ROWS  -- random sample over the whole year
) TO 'data/sample.csv' (HEADER, DELIMITER ',');
```

Then `make load-sample`.
