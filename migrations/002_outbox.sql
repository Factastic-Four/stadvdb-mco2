-- Replication / recovery log (transactional outbox). One statement per file.
CREATE TABLE IF NOT EXISTS replication_log (
  log_id      BIGINT       NOT NULL AUTO_INCREMENT PRIMARY KEY,
  trip_id     BIGINT       NOT NULL,
  op          ENUM('INSERT','UPDATE','DELETE')    NOT NULL,
  payload     JSON         NULL,
  target_node VARCHAR(16)  NOT NULL,
  status      ENUM('PENDING','SENT','FAILED')     NOT NULL DEFAULT 'PENDING',
  attempts    INT          NOT NULL DEFAULT 0,
  created_at  TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  sent_at     TIMESTAMP(6) NULL,
  INDEX idx_log_target_status (target_node, status, log_id)
) ENGINE=InnoDB
