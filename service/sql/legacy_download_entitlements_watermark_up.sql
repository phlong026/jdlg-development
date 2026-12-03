-- 兼容已执行过早期 schema_up 的环境；新装环境中两句均为幂等无操作。
ALTER TABLE legacy_download_entitlement_snapshots
  ADD COLUMN max_order_id BIGINT UNSIGNED NOT NULL DEFAULT 0 AFTER eligible_order_count;

ALTER TABLE legacy_download_entitlement_snapshots
  MODIFY COLUMN completed_at DATETIME NULL DEFAULT NULL;
