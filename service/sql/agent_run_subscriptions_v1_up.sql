-- Manual migration. One user-initiated, single-use subscription per run.
-- The binding hash pins the originating app, template and user OpenID.
CREATE TABLE IF NOT EXISTS agent_run_subscriptions (
  run_id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
  user_id BIGINT UNSIGNED NOT NULL,
  binding_hash BINARY(32) NOT NULL,
  state VARCHAR(16) NOT NULL DEFAULT 'pending',
  provider_error INT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  KEY idx_agent_subscription_pending (state,run_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='甲第AI助手任务单次订阅';
