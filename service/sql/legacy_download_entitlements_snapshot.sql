-- 一次性冻结旧版下载权益。整个文件由 service migrate 在同一 DML 事务内执行。
-- 已有任意 user_memberships 记录的用户（含过期、停用、撤销）由受管会员状态决定，
-- 不纳入旧版兜底；零金额、企业订单和非成功订单也不纳入。
INSERT IGNORE INTO legacy_download_entitlements
  (order_id, order_no, user_id, snapshot_key, captured_at)
SELECT
  uo.id, uo.order_no, uo.user_id, 'pre_managed_membership_v1', NOW()
FROM user_orders uo
LEFT JOIN user_memberships um ON um.user_id = uo.user_id
WHERE um.user_id IS NULL
  AND uo.type = 'recharge'
  AND uo.status = 'success'
  AND uo.amount > 0
  AND COALESCE(uo.order_category, '') IN ('', 'recharge')
  AND NOT EXISTS (
    SELECT 1
    FROM legacy_download_entitlement_snapshots snapshot
    WHERE snapshot.snapshot_key = 'pre_managed_membership_v1'
  );

INSERT INTO legacy_download_entitlement_snapshots
  (snapshot_key, eligible_order_count, completed_at)
SELECT
  'pre_managed_membership_v1', COUNT(*), NOW()
FROM legacy_download_entitlements
WHERE snapshot_key = 'pre_managed_membership_v1'
ON DUPLICATE KEY UPDATE snapshot_key = VALUES(snapshot_key);
