-- Optional schema rollback only after every new writer has stopped.
-- A non-NULL marker is audit evidence. Never remove or infer these values.
-- Use a dedicated session. Close it immediately on any error to release locks.
SET @image_batch_saved_timeout = @@SESSION.lock_wait_timeout;
SET SESSION lock_wait_timeout = 5;
DROP TEMPORARY TABLE IF EXISTS image_batch_rollback_guard;
CREATE TEMPORARY TABLE image_batch_rollback_guard (
    ok TINYINT NOT NULL,
    CONSTRAINT image_batch_evidence_blocks_rollback CHECK (ok = 1)
);
LOCK TABLES ai_image_attempts WRITE;
SELECT COUNT(*), COALESCE(SUM(COLUMN_TYPE='tinyint unsigned' AND IS_NULLABLE='YES' AND COLUMN_DEFAULT IS NULL AND EXTRA=''),0)
INTO @image_batch_exists, @image_batch_compatible
FROM information_schema.columns
WHERE table_schema=DATABASE() AND table_name='ai_image_attempts' AND column_name='batch_slots';
SET @image_batch_has_evidence = 1;
SET @image_batch_probe = IF(@image_batch_compatible=1,
    'SELECT EXISTS(SELECT 1 FROM ai_image_attempts WHERE batch_slots IS NOT NULL) INTO @image_batch_has_evidence',
    'SELECT 1');
PREPARE image_batch_stmt FROM @image_batch_probe;
EXECUTE image_batch_stmt;
DEALLOCATE PREPARE image_batch_stmt;
SET @image_batch_ddl = CASE
    WHEN @image_batch_exists=0 THEN 'SELECT 1'
    WHEN @image_batch_compatible=1 AND @image_batch_has_evidence=0 THEN 'ALTER TABLE ai_image_attempts DROP COLUMN batch_slots, ALGORITHM=INSTANT'
    ELSE 'INSERT INTO image_batch_rollback_guard VALUES (0)'
END;
PREPARE image_batch_stmt FROM @image_batch_ddl;
EXECUTE image_batch_stmt;
DEALLOCATE PREPARE image_batch_stmt;
UNLOCK TABLES;
DROP TEMPORARY TABLE image_batch_rollback_guard;
SET SESSION lock_wait_timeout = @image_batch_saved_timeout;
