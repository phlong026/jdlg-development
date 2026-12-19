-- Optional MySQL 8.0.23+ InnoDB optimization for the personal reading list.
-- Apply separately in a maintenance window after checking metadata locks and disk.
-- The service can query the original columns before, during or after this change.
-- The explicit character sets match scopedRecordSelection on any connection.

SET @tracking_open_ddl = IF(NOT EXISTS(
  SELECT 1 FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='tracking_records' AND column_name='tracking_is_open'
), 'ALTER TABLE tracking_records ADD COLUMN tracking_is_open TINYINT GENERATED ALWAYS AS (CASE WHEN JSON_UNQUOTE(JSON_EXTRACT(payload,_utf8mb4''$.event_type''))=_utf8mb4''page_view'' THEN 1 ELSE 0 END) VIRTUAL INVISIBLE, ALGORITHM=INPLACE, LOCK=NONE', 'SELECT 1');
PREPARE tracking_open_statement FROM @tracking_open_ddl;
EXECUTE tracking_open_statement;
DEALLOCATE PREPARE tracking_open_statement;

SET @tracking_open_ddl = IF(NOT EXISTS(
  SELECT 1 FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='tracking_records' AND column_name='tracking_record_bytes'
), 'ALTER TABLE tracking_records ADD COLUMN tracking_record_bytes VARBINARY(512) GENERATED ALWAYS AS (CAST(record_id AS BINARY)) VIRTUAL INVISIBLE, ALGORITHM=INPLACE, LOCK=NONE', 'SELECT 1');
PREPARE tracking_open_statement FROM @tracking_open_ddl;
EXECUTE tracking_open_statement;
DEALLOCATE PREPARE tracking_open_statement;

SET @tracking_open_ddl = IF(NOT EXISTS(
  SELECT 1 FROM information_schema.statistics
  WHERE table_schema=DATABASE() AND table_name='tracking_records' AND index_name='tracking_visit_open'
), 'ALTER TABLE tracking_records ADD INDEX tracking_visit_open (tenant_id,kind,owner_id,tracking_is_open,occurred_at,tracking_record_bytes), ALGORITHM=INPLACE, LOCK=NONE', 'SELECT 1');
PREPARE tracking_open_statement FROM @tracking_open_ddl;
EXECUTE tracking_open_statement;
DEALLOCATE PREPARE tracking_open_statement;
