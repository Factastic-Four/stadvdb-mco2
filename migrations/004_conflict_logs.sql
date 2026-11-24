-- Conflict log for equal-version replication ties on central. One statement per file.
CREATE TABLE IF NOT EXISTS conflict_log (
  id               BIGINT       NOT NULL AUTO_INCREMENT PRIMARY KEY,
  trip_id          BIGINT       NOT NULL,
  version          INT          NOT NULL,
  source_node      VARCHAR(16)  NOT NULL,
  winner_node      VARCHAR(16)  NOT NULL,
  local_payload    JSON         NOT NULL,
  incoming_payload JSON         NOT NULL,
  created_at       TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  UNIQUE KEY uq_conflict_trip_ver_src (trip_id, version, source_node)
) ENGINE=InnoDB