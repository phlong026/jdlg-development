-- Agent drawing links and business idempotency; no balance or historical row rewrite.
-- Manual migration only. Run with the Agent DDL runner on one connection.
-- Each ALTER is independently replayable after MySQL's implicit DDL commits.

SET @agent_draw_ddl = IF(NOT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND column_name='agent_run_id'), 'ALTER TABLE ai_tasks ADD COLUMN agent_run_id BIGINT UNSIGNED NULL', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(NOT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND column_name='agent_tool_call_id'), 'ALTER TABLE ai_tasks ADD COLUMN agent_tool_call_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NULL', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(NOT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND column_name='agent_dispatch_state'), 'ALTER TABLE ai_tasks ADD COLUMN agent_dispatch_state VARCHAR(24) CHARACTER SET ascii COLLATE ascii_bin NULL', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(NOT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND column_name='agent_dispatched_at'), 'ALTER TABLE ai_tasks ADD COLUMN agent_dispatched_at DATETIME(3) NULL', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(NOT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='user_orders' AND column_name='business_key'), 'ALTER TABLE user_orders ADD COLUMN business_key VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NULL', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(NOT EXISTS(SELECT 1 FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND index_name='uk_ai_task_agent_tool'), 'ALTER TABLE ai_tasks ADD UNIQUE INDEX uk_ai_task_agent_tool (agent_tool_call_id)', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(NOT EXISTS(SELECT 1 FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND index_name='idx_ai_task_agent_run'), 'ALTER TABLE ai_tasks ADD INDEX idx_ai_task_agent_run (agent_run_id)', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(NOT EXISTS(SELECT 1 FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='user_orders' AND index_name='uk_user_order_business'), 'ALTER TABLE user_orders ADD UNIQUE INDEX uk_user_order_business (business_key)', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;


