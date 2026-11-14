-- One statement per file: the migration runner executes each file as a single Exec.
CREATE TABLE IF NOT EXISTS trips (
  trip_id          BIGINT         NOT NULL PRIMARY KEY,
  taxi_type        TINYINT        NOT NULL,
  pickup_datetime  DATETIME       NOT NULL,
  pu_location_id   SMALLINT       NOT NULL,
  fare_amount      DECIMAL(10,2)  NOT NULL,
  pickup_month     TINYINT        NOT NULL,
  version          INT            NOT NULL DEFAULT 1,
  updated_at       TIMESTAMP(6)   NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  INDEX idx_trips_pickup_month (pickup_month)
) ENGINE=InnoDB
