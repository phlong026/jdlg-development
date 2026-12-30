# 历史模板下载权益切换

当前会员的状态、到期时间和下载开关决定其下载权益。没有会员记录的老客户，按首次冻结时符合条件的原始充值订单保留权益。企业充值、零金额、退款和待资金核对的订单不产生兼容资格。任一冻结订单后来进入退款或待核对状态，读取时立即重新判断。每笔订单独立核对。

## 发布顺序

1. 备份订单、会员、流水和权限快照。用本版本二进制运行前两项迁移，准备空表和水位字段。此时小程序可以继续使用。

   ```sh
   ./service migrate legacy_download_entitlements_schema_up.sql legacy_download_entitlements_watermark_up.sql
   ```

2. 让新服务接管充值下单、微信通知、虚拟支付确认和定时补偿。确认旧进程已停止领取新请求、旧任务和数据库写事务已结束，管理脚本也已切到同一写入路径。新服务在冻结完成前兼容老客户的下载。当前小程序使用支付确认流程。早期直充入口在此版本提示用户回充值中心，账务数据保持原值。

3. 记录旧写入者全部退出时的 `SELECT COALESCE(MAX(id), 0) FROM user_orders`。用这个数作下方的 `?`，列出当时尚在途的标准充值。由新服务继续接收通知、查单和补偿。有争议的交易由订单中心创建核对工单，保留订单号、渠道证据和处理人。付款中的用户可等渠道结果；新服务成功结算时会同时写入会员。记录一笔旧客户的原订单和应有资格，供切换前后比对。

   ```sql
   SELECT id, order_no, status, settlement_version FROM user_orders
   WHERE id <= ? AND type = 'recharge' AND amount > 0
     AND COALESCE(order_category, '') IN ('', 'recharge')
     AND status IN ('pending', 'delivering', 'failed');
   ```

4. 在所有成功入账都已经由新服务处理后执行一次冻结。业务事务同时固定订单最大 ID、合格订单集合和完成标记。冻结新老会员期间，正常支付继续由新的原子事务办理。

   ```sh
   ./service migrate legacy_download_entitlements_snapshot.sql
   ```

5. 核对冻结计数、遗漏订单和待核对工单，再验收上一步记录的老客户，以及当前启用支付渠道下的一笔新充值。新充值用订单号核对灵石、流水和对应会员。原已获永久资格的客户应保留原资格。

   ```sql
   SELECT s.max_order_id, s.completed_at, s.eligible_order_count,
          (SELECT COUNT(*) FROM legacy_download_entitlements e WHERE e.snapshot_key=s.snapshot_key) AS actual_rows
   FROM legacy_download_entitlement_snapshots s WHERE s.snapshot_key='pre_managed_membership_v1';

   SELECT uo.id, uo.order_no, uo.user_id, uo.pay_channel
   FROM user_orders uo
   LEFT JOIN user_memberships um ON um.user_id=uo.user_id
   LEFT JOIN legacy_download_entitlements e ON e.order_id=uo.id
     AND e.order_no=uo.order_no AND e.user_id=uo.user_id AND e.snapshot_key='pre_managed_membership_v1'
   WHERE uo.type='recharge' AND uo.status='success' AND uo.amount>0
     AND uo.settlement_version<>4 AND COALESCE(uo.order_category,'') IN ('','recharge')
     AND um.user_id IS NULL AND e.order_id IS NULL;

   SELECT id, order_no, status FROM user_orders WHERE type='recharge' AND settlement_version=4;
   ```

完成时间须有值，两处行数应一致。第二个查询返回的订单需要逐笔对账，第三个查询用于跟踪已隔离的资金疑点。此前已完成过旧版冻结的环境原样保留原订单集合和完成时间，其中 `max_order_id IS NULL` 表示当时没有记录水位。使用全表遗漏查询核对该环境，不凭今天的最大 ID 补写旧水位。

## 重试与回退

冻结失败时，原订单行、完成标记和迁移登记会一并回滚。排除错误后可以重跑同一迁移。重跑已完成的迁移会保留原冻结集合，包括后来退款的原始订单。

回退小程序或后台显示时保留原子支付服务、已升级的数据库结构及快照。若必须回退服务端结算逻辑，暂停新下单，把渠道通知和在途交易保留给可正确记账的处理器，恢复原子结算并完成逐单核对后再开放充值。资金和客户授权记录按业务证据核对，代码回退不会撤销已经发生的交易。
