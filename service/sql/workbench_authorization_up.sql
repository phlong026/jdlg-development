-- Incremental preparation only. Existing certifications are not licenses.
-- UTC epoch milliseconds define [starts_at_ms, expires_at_ms). Fixed seat limit is 10.
-- Run with: ./service migrate workbench_authorization_up.sql

CREATE TABLE IF NOT EXISTS workbench_organizations (
   id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
   name VARCHAR(120) NOT NULL,
   enabled BOOLEAN NOT NULL DEFAULT TRUE,
   starts_at_ms BIGINT NOT NULL,
   expires_at_ms BIGINT NOT NULL,
   note VARCHAR(2000) NOT NULL DEFAULT '',
   created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
   updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
   INDEX idx_workbench_organization_name (name),
   INDEX idx_workbench_organization_validity (enabled,expires_at_ms)
  ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS workbench_organization_members (
   id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
   organization_id BIGINT UNSIGNED NOT NULL,
   user_id BIGINT UNSIGNED NOT NULL,
   enabled BOOLEAN NOT NULL DEFAULT TRUE,
   enabled_user_id BIGINT UNSIGNED GENERATED ALWAYS AS (IF(enabled, user_id, NULL)) STORED,
   created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
   updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
   UNIQUE KEY uk_workbench_member (organization_id,user_id),
   UNIQUE KEY uk_workbench_enabled_user (enabled_user_id),
   INDEX idx_workbench_user_history (user_id,enabled,updated_at,id),
   INDEX idx_workbench_org_seats (organization_id,enabled)
  ) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
