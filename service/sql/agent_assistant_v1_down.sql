-- 甲地AI助手 Agent V1.0 回滚脚本。
-- 仅允许在确认 Agent 数据可丢弃、已完成备份且经过人工审批后执行。
-- 不会自动执行，不得加入 autoStartupMigrations。

DROP TABLE IF EXISTS agent_model_usage;
DROP TABLE IF EXISTS agent_model_catalog;
DROP TABLE IF EXISTS agent_run_events;
DROP TABLE IF EXISTS agent_artifacts;
DROP TABLE IF EXISTS agent_attachments;
DROP TABLE IF EXISTS agent_run_steps;
DROP TABLE IF EXISTS agent_messages;
DROP TABLE IF EXISTS agent_runs;
DROP TABLE IF EXISTS agent_conversations;
