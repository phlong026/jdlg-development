-- 在 certification_refund_review_up.sql 之后单独执行。只记录谁完成复核，永不据此放开旧资格。
ALTER TABLE certification_applications
  ADD COLUMN refund_resolved_by BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '退款人工结案管理员，0 尚未结案';
