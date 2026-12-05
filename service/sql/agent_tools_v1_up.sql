-- Agent multi-step task state. Manual migration only. Run with the Agent DDL
-- runner on one connection. Purely additive; no historical row is rewritten.
-- Each statement is independently replayable after MySQL's implicit DDL commits.

CREATE TABLE IF NOT EXISTS agent_tasks (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  conversation_id BIGINT UNSIGNED NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  goal_json LONGTEXT NULL,
  style_json LONGTEXT NULL,
  plan_json LONGTEXT NULL,
  document_json LONGTEXT NULL,
  counters_json LONGTEXT NULL,
  -- Every write increments it; a writer whose copy is stale is refused.
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_agent_task_conversation (conversation_id),
  KEY idx_agent_task_user (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

SET @agent_tools_ddl = IF(NOT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND column_name='agent_reference_objects'), 'ALTER TABLE ai_tasks ADD COLUMN agent_reference_objects JSON NULL', 'SELECT 1');
PREPARE agent_tools_stmt FROM @agent_tools_ddl;
EXECUTE agent_tools_stmt;
DEALLOCATE PREPARE agent_tools_stmt;

SET @agent_tools_ddl = IF(NOT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='agent_artifacts' AND column_name='role'), 'ALTER TABLE agent_artifacts ADD COLUMN role VARCHAR(24) CHARACTER SET ascii COLLATE ascii_bin NULL', 'SELECT 1');
PREPARE agent_tools_stmt FROM @agent_tools_ddl;
EXECUTE agent_tools_stmt;
DEALLOCATE PREPARE agent_tools_stmt;
