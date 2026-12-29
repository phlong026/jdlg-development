-- Stop all page-book workers before rollback. A nonempty journal may be
-- the sole recoverable copy of a draft. Preserve the table in that case.
DROP TEMPORARY TABLE IF EXISTS agent_book_workspace_guard;
CREATE TEMPORARY TABLE agent_book_workspace_guard (
  empty_table TINYINT NOT NULL CHECK (empty_table = 1)
) ENGINE=InnoDB;
SET @book_empty = 0;
SET @book_guard_sql = IF(EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='agent_page_book_workspaces'), 'SELECT NOT EXISTS(SELECT 1 FROM agent_page_book_workspaces) INTO @book_empty', 'SELECT 1 INTO @book_empty');
PREPARE book_guard_stmt FROM @book_guard_sql;
EXECUTE book_guard_stmt;
DEALLOCATE PREPARE book_guard_stmt;
SET @book_guard_sql = IF(@book_empty = 1, 'DROP TABLE IF EXISTS agent_page_book_workspaces', 'INSERT INTO agent_book_workspace_guard VALUES (0)');
PREPARE book_guard_stmt FROM @book_guard_sql;
EXECUTE book_guard_stmt;
DEALLOCATE PREPARE book_guard_stmt;
DROP TEMPORARY TABLE agent_book_workspace_guard;
