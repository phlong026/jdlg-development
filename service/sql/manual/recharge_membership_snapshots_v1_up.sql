-- 先于新代码单独执行。仅创建新表，不回填、不改写订单与会员。
CREATE TABLE IF NOT EXISTS recharge_membership_snapshots (
  order_id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
  order_no VARCHAR(64) NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  prior_source_order_no VARCHAR(64) NOT NULL DEFAULT '',
  changed TINYINT(1) NOT NULL,
  snapshot_payload MEDIUMBLOB NOT NULL,
  snapshot_sha256 BINARY(32) NOT NULL,
  created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
  UNIQUE KEY uk_recharge_membership_order (order_no),
  KEY idx_recharge_membership_prior (user_id, prior_source_order_no, changed)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='逐充值单会员变更原始凭据，仅追加';
