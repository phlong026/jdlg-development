-- Manual rollback. It refuses to discard any explicit project binding or user
-- preference. Stop Agent admission/dispatch before executing this script.
DROP TEMPORARY TABLE IF EXISTS agent_project_context_rollback_guard;
CREATE TEMPORARY TABLE agent_project_context_rollback_guard (
  ok_flag TINYINT NOT NULL,
  CONSTRAINT agent_project_context_requires_empty CHECK (ok_flag = 1)
) ENGINE=InnoDB;

SET @agent_project_context_ddl = IF(EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='agent_project_contexts'), 'INSERT INTO agent_project_context_rollback_guard SELECT IF(EXISTS(SELECT 1 FROM agent_project_contexts),0,1)', 'SELECT 1');
PREPARE agent_project_context_stmt FROM @agent_project_context_ddl;
EXECUTE agent_project_context_stmt;
DEALLOCATE PREPARE agent_project_context_stmt;

SET @agent_project_context_ddl = IF(EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='agent_project_preferences'), 'INSERT INTO agent_project_context_rollback_guard SELECT IF(EXISTS(SELECT 1 FROM agent_project_preferences),0,1)', 'SELECT 1');
PREPARE agent_project_context_stmt FROM @agent_project_context_ddl;
EXECUTE agent_project_context_stmt;
DEALLOCATE PREPARE agent_project_context_stmt;

SET @agent_project_context_ddl = IF(EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='agent_project_contexts'), 'DROP TABLE agent_project_contexts', 'SELECT 1');
PREPARE agent_project_context_stmt FROM @agent_project_context_ddl;
EXECUTE agent_project_context_stmt;
DEALLOCATE PREPARE agent_project_context_stmt;

SET @agent_project_context_ddl = IF(EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='agent_project_preferences'), 'DROP TABLE agent_project_preferences', 'SELECT 1');
PREPARE agent_project_context_stmt FROM @agent_project_context_ddl;
EXECUTE agent_project_context_stmt;
DEALLOCATE PREPARE agent_project_context_stmt;

DROP TEMPORARY TABLE agent_project_context_rollback_guard;
