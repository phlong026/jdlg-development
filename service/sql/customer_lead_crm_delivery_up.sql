-- 客户管理来源同步检查点表（一次性执行；对应实现 route/crm_sources.go）
-- 新建表直接执行。已有表先确认 history_cursor，再执行 customer_lead_crm_revision_up.sql。
CREATE TABLE IF NOT EXISTS customer_lead_crm_delivery (
 lead_id BIGINT UNSIGNED PRIMARY KEY,
 customer_id VARCHAR(128) NOT NULL DEFAULT '',
 source_hash VARCHAR(64) NOT NULL DEFAULT '',
 attempts INT NOT NULL DEFAULT 0,
 last_error VARCHAR(255) NOT NULL DEFAULT '',
 next_attempt_at DATETIME NULL,
 synced_at DATETIME NULL,
 history_cursor BIGINT NOT NULL DEFAULT 0,
 source_revision BIGINT NOT NULL DEFAULT 0,
 pending_hash VARCHAR(64) NOT NULL DEFAULT '',
 pending_source_hash VARCHAR(64) NOT NULL DEFAULT ''
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- 仅升级旧表时需要（新表已包含该列，重复执行会报 Duplicate column）：
-- ALTER TABLE customer_lead_crm_delivery ADD COLUMN history_cursor BIGINT NOT NULL DEFAULT 0;
