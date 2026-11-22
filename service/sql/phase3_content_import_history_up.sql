-- Retains the job, billing evidence and idempotency key when the actor removes
-- the entry from Recent Imports. Apply before deploying the new import API.
SET @content_import_history_does_exist = (
  SELECT COUNT(*) FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='content_import_jobs'
    AND column_name='history_hidden_at'
);
SET @content_import_history_ddl = IF(@content_import_history_does_exist=0,
  'ALTER TABLE content_import_jobs ADD COLUMN history_hidden_at DATETIME(6) NULL',
  'SELECT 1');
PREPARE content_import_history_stmt FROM @content_import_history_ddl;
EXECUTE content_import_history_stmt;
DEALLOCATE PREPARE content_import_history_stmt;
