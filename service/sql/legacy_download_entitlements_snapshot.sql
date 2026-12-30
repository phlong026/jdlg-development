-- 一次性冻结旧版下载权益。整个文件由 service migrate 在同一 DML 事务内执行。
-- 已有任意 user_memberships 记录的用户（含过期、停用、撤销）由受管会员状态决定，
-- 不纳入旧版兜底；零金额、企业订单和非成功订单也不纳入。
-- 由新支付服务接管所有写入口后再冻结。max_order_id 是冻结水位，
-- 即使误重跑也不会把水位后的新订单吸入历史权益。
INSERT INTO legacy_download_entitlement_snapshots
  (snapshot_key, eligible_order_count, max_order_id, completed_at)
SELECT
  'pre_managed_membership_v1', 0, COALESCE(MAX(id), 0), NULL
FROM user_orders
ON DUPLICATE KEY UPDATE snapshot_key = VALUES(snapshot_key);

INSERT IGNORE INTO legacy_download_entitlements
  (order_id, order_no, user_id, snapshot_key, captured_at)
SELECT
  uo.id, uo.order_no, uo.user_id, 'pre_managed_membership_v1', NOW()
FROM user_orders uo
JOIN legacy_download_entitlement_snapshots snapshot
  ON snapshot.snapshot_key = 'pre_managed_membership_v1'
 AND snapshot.completed_at IS NULL
LEFT JOIN user_memberships um ON um.user_id = uo.user_id
WHERE um.user_id IS NULL
  AND uo.id <= snapshot.max_order_id
  AND uo.type = 'recharge'
  AND uo.status = 'success' AND uo.settlement_version <> 4
  AND uo.amount > 0
  AND COALESCE(uo.order_category, '') IN ('', 'recharge');

UPDATE legacy_download_entitlement_snapshots snapshot
SET snapshot.eligible_order_count = (
      SELECT COUNT(*)
      FROM legacy_download_entitlements entitlement
      WHERE entitlement.snapshot_key = snapshot.snapshot_key
    ),
    snapshot.completed_at = NOW()
WHERE snapshot.snapshot_key = 'pre_managed_membership_v1'
  AND snapshot.completed_at IS NULL;
