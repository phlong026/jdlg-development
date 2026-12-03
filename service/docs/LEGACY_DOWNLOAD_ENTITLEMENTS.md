# 历史模板下载权益冻结

本变更把旧版“任意成功充值即可下载”收敛为一次性、按原始订单保存的兼容权益。受管会员（`user_memberships` 中存在记录）始终以会员状态、到期时间和下载开关为准，过期、停用或撤销后不会再回退到旧充值记录。

## 发布顺序

在新服务代码启动前，于目标环境备份并依次执行：

```bash
./service migrate legacy_download_entitlements_schema_up.sql legacy_download_entitlements_snapshot.sql
```

两个脚本都不在 `autoStartupMigrations` 中。第一个脚本只建表；第二个脚本在单个 DML 事务内冻结当时满足以下条件的原始订单 ID：标准充值、成功、正金额、无任何受管会员记录。完成标记写入后，重跑脚本不会吸收后续新订单。

服务代码对“表未创建或冻结未完成”保留严格的旧充值查询降级，因此误先启动代码不会立刻丢失老客户权益；但在冻结完成前，新充值仍会暂时沿用旧逻辑，不能把该降级状态作为正式发布终态。

## 验证与回滚

冻结后核对：

```sql
SELECT snapshot_key, eligible_order_count, completed_at
FROM legacy_download_entitlement_snapshots
WHERE snapshot_key = 'pre_managed_membership_v1';

SELECT COUNT(*) AS actual_rows
FROM legacy_download_entitlements
WHERE snapshot_key = 'pre_managed_membership_v1';
```

两处数量应一致。退款或撤销不删除冻结行；权限查询会实时联结原订单并要求其仍为合格成功订单，因此退款立即失效，恢复订单状态时也可恢复对应老权益。

应用回滚只回滚代码，保留这两张快照表和原始订单行。它们是不可重新推断的历史事实，不提供破坏性 down 脚本；如需再次上线，新代码会继续读取同一批冻结订单，不会丢失老客户权益。
