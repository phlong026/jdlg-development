-- Only new transfers carry this immutable payout evidence. Do not infer identities for legacy bills.
CREATE TABLE IF NOT EXISTS withdrawal_transfers (
  order_no VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL PRIMARY KEY,
  user_id BIGINT UNSIGNED NOT NULL,
  request_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  merchant_id VARCHAR(64) NOT NULL,
  app_id VARCHAR(64) NOT NULL,
  openid VARCHAR(128) NOT NULL,
  scene_id VARCHAR(64) NOT NULL,
  amount_fen BIGINT NOT NULL,
  stones BIGINT NOT NULL,
  transfer_bill_no VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NULL,
  confirmation_package TEXT NULL COMMENT '仅待确认原单使用，终态清除',
  provider_state VARCHAR(32) NOT NULL DEFAULT 'RESERVED',
  next_check_at DATETIME NULL,
  check_count INT UNSIGNED NOT NULL DEFAULT 0,
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  UNIQUE KEY uk_transfer_bill (transfer_bill_no),
  UNIQUE KEY uk_user_request (user_id,request_id),
  KEY idx_check (next_check_at,order_no),
  KEY idx_user_state (user_id,provider_state)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='商家提现收款身份、金额和原单查单进度';
