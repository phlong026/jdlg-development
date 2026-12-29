-- Run in a dedicated MySQL 8 session after the existing ledger is installed.
-- No historical slots are inferred. Fail instead of copying a busy table.
SET @image_batch_saved_timeout = @@SESSION.lock_wait_timeout;
SET SESSION lock_wait_timeout = 5;
DROP TEMPORARY TABLE IF EXISTS image_batch_schema_guard;
CREATE TEMPORARY TABLE image_batch_schema_guard (
    ok TINYINT NOT NULL,
    CONSTRAINT image_batch_schema_mismatch CHECK (ok = 1)
);
SELECT COUNT(*), COALESCE(SUM(COLUMN_TYPE='tinyint unsigned' AND IS_NULLABLE='YES' AND COLUMN_DEFAULT IS NULL AND EXTRA=''),0)
INTO @image_batch_exists, @image_batch_compatible
FROM information_schema.columns
WHERE table_schema=DATABASE() AND table_name='ai_image_attempts' AND column_name='batch_slots';
SET @image_batch_ddl = CASE
    WHEN @image_batch_exists=0 THEN 'ALTER TABLE ai_image_attempts ADD COLUMN batch_slots TINYINT UNSIGNED NULL, ALGORITHM=INSTANT'
    WHEN @image_batch_compatible=1 THEN 'SELECT 1'
    ELSE 'INSERT INTO image_batch_schema_guard VALUES (0)'
END;
PREPARE image_batch_stmt FROM @image_batch_ddl;
EXECUTE image_batch_stmt;
DEALLOCATE PREPARE image_batch_stmt;
DROP TEMPORARY TABLE image_batch_schema_guard;
SET SESSION lock_wait_timeout = @image_batch_saved_timeout;
