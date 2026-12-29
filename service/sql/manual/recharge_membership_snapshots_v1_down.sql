-- 先停用依赖快照的应用版本。只允许删除空表，一旦已有凭据必须原样留存。
-- 必须在同一个独立连接中一次执行，出错立即停止并断开连接。
LOCK TABLES recharge_membership_snapshots WRITE;
SET @snapshot_rollback_sql = IF(
    EXISTS(SELECT 1 FROM recharge_membership_snapshots),
    'SELECT ''retained_nonempty'' AS recharge_membership_snapshot_rollback',
    'DROP TABLE recharge_membership_snapshots'
);
PREPARE snapshot_rollback FROM @snapshot_rollback_sql;
EXECUTE snapshot_rollback;
DEALLOCATE PREPARE snapshot_rollback;
UNLOCK TABLES;
