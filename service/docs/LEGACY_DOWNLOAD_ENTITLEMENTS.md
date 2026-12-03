# 历史模板下载权益冻结

本变更把旧版“任意成功充值即可下载”收敛为一次性、按原始订单保存的兼容权益。受管会员（`user_memberships` 中存在记录）始终以会员状态、到期时间和下载开关为准，过期、停用或撤销后不会再回退到旧充值记录。

## 切换顺序

不能在旧支付仍可落单时直接冻结。`max_order_id` 只能隔离水位后的新订单，不能阻止一个水位内的 `pending` 订单稍后被旧进程改成 `success`。按以下顺序执行：

1. 备份数据库，准备已通过测试的新版本。该版本的微信支付与虚拟支付正常充值必须在同一事务内写成功订单、灵石/流水和明确的受管会员；企业充值、认证和消费订单不属于旧下载权益。
2. 进入支付维护窗口：停止旧服务实例、虚拟支付 confirm/推送/补偿任务以及所有管理脚本，不再接收支付通知。旧的 `/api/v1/miniprogram/user/recharge` 会直接写成功充值但不写受管会员，正式切换后必须保持不可达，直到支付实现将其移除或纳入同一受管会员事务。
3. 排空旧写入，以下结果必须为 `0`；非零时继续处理或将明确失败的订单置为终态，不能带着中间态冻结。

```sql
SELECT COUNT(*) AS in_flight_standard_recharges
FROM user_orders
WHERE type = 'recharge'
  AND status IN ('pending', 'delivering')
  AND amount > 0
  AND COALESCE(order_category, '') IN ('', 'recharge');
```

4. 记录切换前最后一笔真实成功标准充值，确认它尚无受管会员时将由历史快照承接；如已有受管会员，则由受管状态承接。随后依次执行：

```bash
./service migrate legacy_download_entitlements_schema_up.sql legacy_download_entitlements_watermark_up.sql legacy_download_entitlements_snapshot.sql
```

三个脚本都不在 `autoStartupMigrations` 中。第一个脚本建表，第二个脚本幂等补齐早期表结构的水位字段；第三个脚本先在同一个 DML 事务内记录当时的 `MAX(user_orders.id)`，再冻结水位内满足以下条件的原始订单 ID：标准充值、成功、正金额、无任何受管会员记录。完成标记写入后，重跑脚本既不会移动水位，也不会吸收后续新订单。

服务代码对“表未创建或冻结未完成”保留严格的旧充值查询降级，因此误先启动代码不会立刻丢失老客户权益；但在冻结完成前，新充值仍会暂时沿用旧逻辑，不能把该降级状态作为正式发布终态。

5. 核对冻结水位和水位内覆盖，两个查询都符合预期后才能启动新版本：

```sql
SELECT snapshot_key, max_order_id, eligible_order_count, completed_at
FROM legacy_download_entitlement_snapshots
WHERE snapshot_key = 'pre_managed_membership_v1';

SELECT COUNT(*) AS uncovered_pre_cutover_orders
FROM user_orders uo
JOIN legacy_download_entitlement_snapshots snapshot
  ON snapshot.snapshot_key = 'pre_managed_membership_v1'
LEFT JOIN user_memberships um ON um.user_id = uo.user_id
LEFT JOIN legacy_download_entitlements entitlement ON entitlement.order_id = uo.id
WHERE uo.id <= snapshot.max_order_id
  AND uo.type = 'recharge' AND uo.status = 'success' AND uo.amount > 0
  AND COALESCE(uo.order_category, '') IN ('', 'recharge')
  AND um.user_id IS NULL AND entitlement.order_id IS NULL;
```

`uncovered_pre_cutover_orders` 必须为 `0`。启动新版本、恢复真实支付入口后，立即完成微信支付和虚拟支付各一笔小额真实交易；在下一次充值覆盖 `source_order_no` 前，逐笔核对订单与会员由同一笔订单关联：

```sql
SELECT uo.id, uo.order_no, uo.status, uo.pay_channel,
       um.status AS membership_status,
       um.source_order_no,
       um.template_download_enabled,
       um.expired_at
FROM user_orders uo
LEFT JOIN user_memberships um
  ON um.user_id = uo.user_id AND um.source_order_no = uo.order_no
WHERE uo.order_no IN ('替换为微信支付订单号', '替换为虚拟支付订单号');
```

两笔订单都应为 `success`，且各自能关联到 `active` 的受管会员。持续观察水位后的缺口；正常支付、管理脚本或其他写入者都不能产生新的无受管会员标准成功充值：

```sql
SELECT uo.id, uo.order_no, uo.user_id, uo.pay_channel, uo.created_at
FROM user_orders uo
JOIN legacy_download_entitlement_snapshots snapshot
  ON snapshot.snapshot_key = 'pre_managed_membership_v1'
LEFT JOIN user_memberships um ON um.user_id = uo.user_id
WHERE uo.id > snapshot.max_order_id
  AND uo.type = 'recharge' AND uo.status = 'success' AND uo.amount > 0
  AND COALESCE(uo.order_category, '') IN ('', 'recharge')
  AND um.user_id IS NULL
ORDER BY uo.id;
```

结果必须为空。出现记录时立即再次停写：不得把它追加到历史快照；应按该订单真实支付档位补齐受管会员并核对灵石和流水，确认写入者已经迁移后再恢复。

## 验证与回滚

冻结后核对：

```sql
SELECT snapshot_key, max_order_id, eligible_order_count, completed_at
FROM legacy_download_entitlement_snapshots
WHERE snapshot_key = 'pre_managed_membership_v1';

SELECT COUNT(*) AS actual_rows
FROM legacy_download_entitlements
WHERE snapshot_key = 'pre_managed_membership_v1';
```

两处数量应一致。退款或撤销不删除冻结行；权限查询会实时联结原订单并要求其仍为合格成功订单，因此退款立即失效，恢复订单状态时也可恢复对应老权益。

若冻结 SQL 失败，事务会同时回滚权益行、快照完成标记和 `app_data_migrations` 登记。保持支付停写，修复原因后原样重跑三个迁移；只有 `completed_at` 非空且上述覆盖检查为零才算冻结完成。不要手工伪造完成标记。

应用回滚只回滚代码，保留这两张快照表和原始订单行。它们是不可重新推断的历史事实，不提供破坏性 down 脚本；如需再次上线，新代码会继续读取同一批冻结订单，不会丢失老客户权益。
