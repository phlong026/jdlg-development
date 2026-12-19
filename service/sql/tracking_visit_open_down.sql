-- Only undo the derived index and virtual columns created by the paired upgrade.
-- Original event records remain untouched. The reading list uses the same query.

SET @tracking_open_ddl = IF(EXISTS(
  SELECT 1 FROM information_schema.statistics
  WHERE table_schema=DATABASE() AND table_name='tracking_records' AND index_name='tracking_visit_open'
), 'ALTER TABLE tracking_records DROP INDEX tracking_visit_open, ALGORITHM=INPLACE, LOCK=NONE', 'SELECT 1');
PREPARE tracking_open_statement FROM @tracking_open_ddl;
EXECUTE tracking_open_statement;
DEALLOCATE PREPARE tracking_open_statement;

SET @tracking_open_ddl = IF(EXISTS(
  SELECT 1 FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='tracking_records' AND column_name='tracking_record_bytes'
), 'ALTER TABLE tracking_records DROP COLUMN tracking_record_bytes, ALGORITHM=INPLACE, LOCK=NONE', 'SELECT 1');
PREPARE tracking_open_statement FROM @tracking_open_ddl;
EXECUTE tracking_open_statement;
DEALLOCATE PREPARE tracking_open_statement;

SET @tracking_open_ddl = IF(EXISTS(
  SELECT 1 FROM information_schema.columns
  WHERE table_schema=DATABASE() AND table_name='tracking_records' AND column_name='tracking_is_open'
), 'ALTER TABLE tracking_records DROP COLUMN tracking_is_open, ALGORITHM=INPLACE, LOCK=NONE', 'SELECT 1');
PREPARE tracking_open_statement FROM @tracking_open_ddl;
EXECUTE tracking_open_statement;
DEALLOCATE PREPARE tracking_open_statement;
