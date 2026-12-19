-- Explicit project-to-Agent bindings and user-scoped cross-session preferences.
-- Manual Agent migration: project access is rechecked by the binding route.
CREATE TABLE IF NOT EXISTS agent_project_contexts (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  conversation_id BIGINT UNSIGNED NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  project_id VARCHAR(128) NOT NULL,
  project_json LONGTEXT NOT NULL,
  notes_json LONGTEXT NOT NULL,
  source VARCHAR(32) NOT NULL,
  bound_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_agent_project_context_conversation (conversation_id),
  KEY idx_agent_project_context_user_project (user_id,project_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS agent_project_preferences (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  user_id BIGINT UNSIGNED NOT NULL,
  project_id VARCHAR(128) NOT NULL,
  preference_key VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  value_json LONGTEXT NOT NULL,
  source VARCHAR(32) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  deleted_at DATETIME(3) NULL,
  UNIQUE KEY uk_agent_project_preference (user_id,project_id,preference_key),
  KEY idx_agent_project_preference_active (user_id,project_id,deleted_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
