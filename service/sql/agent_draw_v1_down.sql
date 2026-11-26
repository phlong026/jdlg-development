-- Manual rollback. Stop Agent admission/dispatch first; the database guard
-- refuses to discard task links, tool history or business idempotency evidence.
-- Legacy rows and all wallet balances are preserved. Requires MySQL 8.0.16+.

DROP TEMPORARY TABLE IF EXISTS agent_draw_rollback_guard;
CREATE TEMPORARY TABLE agent_draw_rollback_guard (
  ok_flag TINYINT NOT NULL,
  CONSTRAINT agent_draw_requires_no_agent_data CHECK (ok_flag = 1)
) ENGINE=InnoDB;
INSERT INTO agent_draw_rollback_guard SELECT IF(EXISTS(SELECT 1 FROM ai_tasks WHERE LEFT(task_no,4)='agt_'),0,1);

SET @agent_draw_ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND column_name='agent_run_id'), 'INSERT INTO agent_draw_rollback_guard SELECT IF(EXISTS(SELECT 1 FROM ai_tasks WHERE agent_run_id IS NOT NULL),0,1)', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND column_name='agent_tool_call_id'), 'INSERT INTO agent_draw_rollback_guard SELECT IF(EXISTS(SELECT 1 FROM ai_tasks WHERE agent_tool_call_id IS NOT NULL),0,1)', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='user_orders' AND column_name='business_key'), 'INSERT INTO agent_draw_rollback_guard SELECT IF(EXISTS(SELECT 1 FROM user_orders WHERE business_key IS NOT NULL),0,1)', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='agent_run_steps'), 'INSERT INTO agent_draw_rollback_guard SELECT IF(EXISTS(SELECT 1 FROM agent_run_steps WHERE tool_call_id IS NOT NULL OR LEFT(child_task_no,4)=''agt_''),0,1)', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(EXISTS(SELECT 1 FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='user_orders' AND index_name='uk_user_order_business'), 'ALTER TABLE user_orders DROP INDEX uk_user_order_business', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(EXISTS(SELECT 1 FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND index_name='idx_ai_task_agent_run'), 'ALTER TABLE ai_tasks DROP INDEX idx_ai_task_agent_run', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(EXISTS(SELECT 1 FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND index_name='uk_ai_task_agent_tool'), 'ALTER TABLE ai_tasks DROP INDEX uk_ai_task_agent_tool', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='user_orders' AND column_name='business_key'), 'ALTER TABLE user_orders DROP COLUMN business_key', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND column_name='agent_dispatched_at'), 'ALTER TABLE ai_tasks DROP COLUMN agent_dispatched_at', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND column_name='agent_dispatch_state'), 'ALTER TABLE ai_tasks DROP COLUMN agent_dispatch_state', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND column_name='agent_tool_call_id'), 'ALTER TABLE ai_tasks DROP COLUMN agent_tool_call_id', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

SET @agent_draw_ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='ai_tasks' AND column_name='agent_run_id'), 'ALTER TABLE ai_tasks DROP COLUMN agent_run_id', 'SELECT 1');
PREPARE agent_draw_stmt FROM @agent_draw_ddl;
EXECUTE agent_draw_stmt;
DEALLOCATE PREPARE agent_draw_stmt;

DROP TEMPORARY TABLE agent_draw_rollback_guard;

