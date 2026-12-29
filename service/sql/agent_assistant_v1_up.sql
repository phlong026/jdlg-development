-- 甲地AI助手 Agent V1.0：仅新增 Agent 业务数据表。
-- 本迁移必须通过 `./service migrate agent_assistant_v1_up.sql` 人工执行。
-- 不加入 autoStartupMigrations：先备份数据库并在目标 MySQL 版本验证后再执行。
-- 所有业务关系采用逻辑关联，不使用级联外键；历史记录按软删除/保留策略管理。
-- COS 原始文件元数据继续复用 oss_files；AI 生图子任务继续复用 ai_tasks。

CREATE TABLE IF NOT EXISTS agent_conversations (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  conversation_no VARCHAR(40) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  title VARCHAR(128) NOT NULL DEFAULT '',
  summary_json LONGTEXT NULL,
  last_run_id BIGINT UNSIGNED NULL,
  status VARCHAR(24) NOT NULL DEFAULT 'active',
  last_message_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_agent_conversation_no (conversation_no),
  KEY idx_agent_conversation_user_recent (user_id, status, last_message_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='甲地AI助手会话';

CREATE TABLE IF NOT EXISTS agent_runs (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  task_no VARCHAR(40) NOT NULL,
  conversation_id BIGINT UNSIGNED NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  parent_run_id BIGINT UNSIGNED NULL,
  model_code VARCHAR(64) NOT NULL DEFAULT '',
  provider_code VARCHAR(64) NOT NULL DEFAULT '',
  model_id VARCHAR(128) NOT NULL DEFAULT '',
  status VARCHAR(32) NOT NULL DEFAULT 'queued',
  current_stage VARCHAR(64) NOT NULL DEFAULT 'queued',
  user_prompt TEXT NOT NULL,
  design_brief_json LONGTEXT NULL,
  context_ciphertext LONGTEXT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  attempt_count INT UNSIGNED NOT NULL DEFAULT 0,
  lease_owner VARCHAR(128) NOT NULL DEFAULT '',
  lease_until DATETIME(3) NULL,
  heartbeat_at DATETIME(3) NULL,
  next_retry_at DATETIME(3) NULL,
  cancel_requested TINYINT(1) NOT NULL DEFAULT 0,
  input_tokens BIGINT UNSIGNED NOT NULL DEFAULT 0,
  output_tokens BIGINT UNSIGNED NOT NULL DEFAULT 0,
  estimated_cost_microusd BIGINT UNSIGNED NOT NULL DEFAULT 0,
  error_code VARCHAR(64) NOT NULL DEFAULT '',
  error_message VARCHAR(1000) NOT NULL DEFAULT '',
  started_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_agent_run_task_no (task_no),
  UNIQUE KEY uk_agent_run_idempotency (user_id, idempotency_key),
  KEY idx_agent_run_queue (status, next_retry_at, id),
  KEY idx_agent_run_user_recent (user_id, created_at, id),
  KEY idx_agent_run_conversation (conversation_id, created_at, id),
  KEY idx_agent_run_lease (status, lease_until)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='甲地AI助手任务执行';

CREATE TABLE IF NOT EXISTS agent_messages (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  conversation_id BIGINT UNSIGNED NOT NULL,
  run_id BIGINT UNSIGNED NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  role VARCHAR(16) NOT NULL,
  message_type VARCHAR(24) NOT NULL DEFAULT 'text',
  content_text LONGTEXT NULL,
  content_json LONGTEXT NULL,
  sequence_no BIGINT UNSIGNED NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_agent_message_sequence (conversation_id, sequence_no),
  KEY idx_agent_message_run (run_id, sequence_no),
  KEY idx_agent_message_user_recent (user_id, created_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='甲地AI助手可见消息';

CREATE TABLE IF NOT EXISTS agent_run_steps (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  run_id BIGINT UNSIGNED NOT NULL,
  step_code VARCHAR(64) NOT NULL,
  step_name VARCHAR(128) NOT NULL DEFAULT '',
  step_order INT UNSIGNED NOT NULL DEFAULT 0,
  status VARCHAR(24) NOT NULL DEFAULT 'pending',
  progress TINYINT UNSIGNED NOT NULL DEFAULT 0,
  tool_name VARCHAR(64) NOT NULL DEFAULT '',
  tool_call_id VARCHAR(128) NULL,
  tool_arguments_json LONGTEXT NULL,
  tool_result_summary LONGTEXT NULL,
  child_task_no VARCHAR(40) NOT NULL DEFAULT '',
  error_code VARCHAR(64) NOT NULL DEFAULT '',
  error_message VARCHAR(1000) NOT NULL DEFAULT '',
  started_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_agent_step_tool_call (tool_call_id),
  KEY idx_agent_step_run_order (run_id, step_order, id),
  KEY idx_agent_step_child_task (child_task_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='甲地AI助手任务步骤与工具调用';

CREATE TABLE IF NOT EXISTS agent_attachments (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  attachment_no VARCHAR(40) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  conversation_id BIGINT UNSIGNED NULL,
  run_id BIGINT UNSIGNED NULL,
  oss_file_id BIGINT UNSIGNED NOT NULL,
  file_name VARCHAR(255) NOT NULL DEFAULT '',
  mime_type VARCHAR(128) NOT NULL DEFAULT '',
  file_size BIGINT UNSIGNED NOT NULL DEFAULT 0,
  sha256 CHAR(64) NOT NULL DEFAULT '',
  file_kind VARCHAR(24) NOT NULL DEFAULT 'other',
  parse_status VARCHAR(24) NOT NULL DEFAULT 'pending',
  openai_file_id VARCHAR(128) NOT NULL DEFAULT '',
  openai_file_deleted_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  deleted_at DATETIME(3) NULL,
  UNIQUE KEY uk_agent_attachment_no (attachment_no),
  KEY idx_agent_attachment_user (user_id, created_at, id),
  KEY idx_agent_attachment_conversation (conversation_id, user_id),
  KEY idx_agent_attachment_run (run_id, user_id),
  KEY idx_agent_attachment_oss_file (oss_file_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='甲地AI助手输入附件';

CREATE TABLE IF NOT EXISTS agent_artifacts (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  artifact_no VARCHAR(40) NOT NULL,
  conversation_id BIGINT UNSIGNED NOT NULL,
  run_id BIGINT UNSIGNED NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  parent_artifact_id BIGINT UNSIGNED NULL,
  artifact_type VARCHAR(24) NOT NULL,
  version_no INT UNSIGNED NOT NULL DEFAULT 1,
  oss_file_id BIGINT UNSIGNED NULL,
  object_key VARCHAR(512) NOT NULL DEFAULT '',
  child_ai_task_no VARCHAR(40) NOT NULL DEFAULT '',
  title VARCHAR(255) NOT NULL DEFAULT '',
  description TEXT NULL,
  metadata_json LONGTEXT NULL,
  status VARCHAR(24) NOT NULL DEFAULT 'ready',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_agent_artifact_no (artifact_no),
  -- Independent results each start at version 1; revisions follow parent_artifact_id.
  KEY idx_agent_artifact_conversation (conversation_id, created_at, id),
  KEY idx_agent_artifact_run (run_id, created_at, id),
  KEY idx_agent_artifact_user (user_id, created_at, id),
  KEY idx_agent_artifact_parent (parent_artifact_id),
  KEY idx_agent_artifact_oss_file (oss_file_id),
  KEY idx_agent_artifact_child_task (child_ai_task_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='甲地AI助手生成成果与版本';

CREATE TABLE IF NOT EXISTS agent_run_events (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  run_id BIGINT UNSIGNED NOT NULL,
  event_seq BIGINT UNSIGNED NOT NULL,
  event_type VARCHAR(64) NOT NULL,
  payload_json LONGTEXT NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_agent_event_sequence (run_id, event_seq),
  KEY idx_agent_event_created (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='甲地AI助手可恢复任务事件';

CREATE TABLE IF NOT EXISTS agent_model_catalog (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  model_code VARCHAR(64) NOT NULL,
  display_name VARCHAR(64) NOT NULL,
  provider_code VARCHAR(64) NOT NULL,
  api_config_id BIGINT UNSIGNED NULL,
  model_id VARCHAR(128) NOT NULL,
  capability_json LONGTEXT NULL,
  reasoning_efforts_json VARCHAR(128) NULL,
  reasoning_effort VARCHAR(16) NOT NULL DEFAULT '',
  is_enabled TINYINT(1) NOT NULL DEFAULT 1,
  is_default TINYINT(1) NOT NULL DEFAULT 0,
  sort_order INT NOT NULL DEFAULT 0,
  input_price_per_million BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT 'micro-USD per million input tokens',
  cached_input_price_per_million BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT 'micro-USD per million cached input tokens',
  output_price_per_million BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT 'micro-USD per million output tokens',
  currency VARCHAR(8) NOT NULL DEFAULT 'USD',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_agent_model_code (model_code),
  KEY idx_agent_model_enabled_sort (is_enabled, sort_order, id),
  KEY idx_agent_model_provider (provider_code, api_config_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='甲地AI助手模型目录';

CREATE TABLE IF NOT EXISTS agent_model_usage (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  run_id BIGINT UNSIGNED NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  request_seq INT UNSIGNED NOT NULL,
  provider_code VARCHAR(64) NOT NULL DEFAULT '',
  model_id VARCHAR(128) NOT NULL DEFAULT '',
  response_id VARCHAR(128) NOT NULL DEFAULT '',
  input_tokens BIGINT UNSIGNED NOT NULL DEFAULT 0,
  output_tokens BIGINT UNSIGNED NOT NULL DEFAULT 0,
  cached_input_tokens BIGINT UNSIGNED NOT NULL DEFAULT 0,
  input_price_per_million BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT 'request price snapshot: micro-USD per million tokens',
  cached_input_price_per_million BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT 'request cached price snapshot: micro-USD per million tokens',
  output_price_per_million BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT 'request output price snapshot: micro-USD per million tokens',
  estimated_cost_microusd BIGINT UNSIGNED NOT NULL DEFAULT 0,
  currency VARCHAR(8) NOT NULL DEFAULT 'USD',
  request_status VARCHAR(24) NOT NULL DEFAULT 'success',
  error_code VARCHAR(64) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_agent_usage_request (run_id, request_seq),
  KEY idx_agent_usage_user_recent (user_id, created_at, id),
  KEY idx_agent_usage_provider_model (provider_code, model_id, created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='甲地AI助手模型调用成本';
