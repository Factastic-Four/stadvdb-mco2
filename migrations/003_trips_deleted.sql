-- Soft delete flag (ALGORITHMS A.1, C.7). One statement per file. The runner skips it when the column exists.
ALTER TABLE trips ADD COLUMN deleted TINYINT(1) NOT NULL DEFAULT 0
