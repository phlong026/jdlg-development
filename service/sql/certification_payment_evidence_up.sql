-- 仅用于尚缺以下六列的旧库。先核对 information_schema.columns，已有部分列时逐列比对类型和缺项。
-- 两张表分步执行。DDL 不会随事务回滚，不支持 INSTANT 时停止并评估维护窗口。
-- NULL 表示未知环境或没有可验证的回执，不能推断正式环境、退款成功或已完成结算。
ALTER TABLE user_orders
  ADD COLUMN updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  ADD COLUMN xpay_env TINYINT UNSIGNED NULL DEFAULT NULL COMMENT '原单虚拟支付环境，历史未知为 NULL',
  ADD COLUMN settlement_version TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '充值结算证据版本',
  ADD COLUMN xpay_refund_id VARCHAR(64) NULL DEFAULT NULL COMMENT '商户发起虚拟支付退款号',
  ADD COLUMN xpay_refund_wx_id VARCHAR(128) NULL DEFAULT NULL COMMENT '微信虚拟支付退款号',
  ALGORITHM=INSTANT;

ALTER TABLE xpay_message_logs
  ADD COLUMN pinned_success TINYINT(1) NOT NULL DEFAULT 0 COMMENT '已验签且业务匹配的成功退款候选',
  ALGORITHM=INSTANT;
