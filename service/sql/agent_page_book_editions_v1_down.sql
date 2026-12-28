-- Manual rollback. Stop page-book publication first. Refuse to discard a
-- published edition so a mistaken rollback cannot orphan private PDF objects.

DROP TEMPORARY TABLE IF EXISTS agent_page_book_rollback_guard;
CREATE TEMPORARY TABLE agent_page_book_rollback_guard (
  ok_flag TINYINT NOT NULL,
  CONSTRAINT agent_page_book_requires_empty_table CHECK (ok_flag = 1)
) ENGINE=InnoDB;

-- Do not rely on a driver stopping after the CHECK fails. Until a successful
-- probe has confirmed an empty (or absent) table, never prepare DROP TABLE.
SET @agent_page_book_empty = 0;
SET @agent_page_book_ddl = IF(EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='agent_page_book_editions'), 'SELECT NOT EXISTS(SELECT 1 FROM agent_page_book_editions) INTO @agent_page_book_empty', 'SELECT 1 INTO @agent_page_book_empty');
PREPARE agent_page_book_stmt FROM @agent_page_book_ddl;
EXECUTE agent_page_book_stmt;
DEALLOCATE PREPARE agent_page_book_stmt;

SET @agent_page_book_ddl = IF(@agent_page_book_empty = 1, 'DROP TABLE IF EXISTS agent_page_book_editions', 'INSERT INTO agent_page_book_rollback_guard VALUES (0)');
PREPARE agent_page_book_stmt FROM @agent_page_book_ddl;
EXECUTE agent_page_book_stmt;
DEALLOCATE PREPARE agent_page_book_stmt;
DROP TEMPORARY TABLE agent_page_book_rollback_guard;
