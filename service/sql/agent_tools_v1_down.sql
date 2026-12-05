-- Manual rollback. Stop Agent admission/dispatch first. Refuses to discard any
-- task progress or row that uses the new columns; structures are dropped only
-- when unused, so the pair stays replayable in both directions. MySQL 8.0.16+.

DROP TEMPORARY TABLE IF EXISTS agent_tools_rollback_guard;
CREATE TEMPORARY TABLE agent_tools_rollback_guard (
  ok_flag TINYINT NOT NULL,
  CONSTRAINT agent_tools_requires_no_task_state CHECK (ok_flag = 1)
) ENGINE=InnoDB;

SET @agent_tools_ddl = IF(EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='agent_tasks'), 'INSERT INTO agent_tools_rollback_guard SELECT IF(EXISTS(SELECT 1 FROM agent_tasks),0,1)', 'SELECT 1');
PREPARE agent_tools_stmt FROM @agent_tools_ddl;
EXECUTE agent_tools_stmt;
DEALLOCATE PREPARE agent_tools_stmt;

SET @agent_tools_ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND column_name='agent_reference_objects'), 'INSERT INTO agent_tools_rollback_guard SELECT IF(EXISTS(SELECT 1 FROM ai_tasks WHERE agent_reference_objects IS NOT NULL),0,1)', 'SELECT 1');
PREPARE agent_tools_stmt FROM @agent_tools_ddl;
EXECUTE agent_tools_stmt;
DEALLOCATE PREPARE agent_tools_stmt;

SET @agent_tools_ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='agent_artifacts' AND column_name='role'), 'INSERT INTO agent_tools_rollback_guard SELECT IF(EXISTS(SELECT 1 FROM agent_artifacts WHERE role IS NOT NULL),0,1)', 'SELECT 1');
PREPARE agent_tools_stmt FROM @agent_tools_ddl;
EXECUTE agent_tools_stmt;
DEALLOCATE PREPARE agent_tools_stmt;

SET @agent_tools_ddl = IF(EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='agent_tasks'), 'DROP TABLE agent_tasks', 'SELECT 1');
PREPARE agent_tools_stmt FROM @agent_tools_ddl;
EXECUTE agent_tools_stmt;
DEALLOCATE PREPARE agent_tools_stmt;

SET @agent_tools_ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='agent_artifacts' AND column_name='role'), 'ALTER TABLE agent_artifacts DROP COLUMN role', 'SELECT 1');
PREPARE agent_tools_stmt FROM @agent_tools_ddl;
EXECUTE agent_tools_stmt;
DEALLOCATE PREPARE agent_tools_stmt;

SET @agent_tools_ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND column_name='agent_reference_objects'), 'ALTER TABLE ai_tasks DROP COLUMN agent_reference_objects', 'SELECT 1');
PREPARE agent_tools_stmt FROM @agent_tools_ddl;
EXECUTE agent_tools_stmt;
DEALLOCATE PREPARE agent_tools_stmt;

DROP TEMPORARY TABLE agent_tools_rollback_guard;
