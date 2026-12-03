-- 历史下载权益只保存“首次冻结时真实存在的原始订单 ID”。
-- 本文件仅建表；数据冻结必须在发布新代码前显式执行
-- legacy_download_entitlements_snapshot.sql，不加入 autoStartupMigrations。
CREATE TABLE IF NOT EXISTS legacy_download_entitlement_snapshots (
  snapshot_key VARCHAR(64) NOT NULL PRIMARY KEY,
  eligible_order_count BIGINT UNSIGNED NOT NULL DEFAULT 0,
  max_order_id BIGINT UNSIGNED NOT NULL DEFAULT 0,
  completed_at DATETIME NULL DEFAULT NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS legacy_download_entitlements (
  order_id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
  order_no VARCHAR(64) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  snapshot_key VARCHAR(64) NOT NULL,
  captured_at DATETIME NOT NULL,
  UNIQUE KEY uk_legacy_download_order_no (order_no),
  KEY idx_legacy_download_user_snapshot (user_id, snapshot_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
