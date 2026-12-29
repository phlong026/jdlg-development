# 充值会员凭据与退款复核

普通充值结算会在同一事务内写入余额、充值流水、会员、逐单快照和订单终态。每张订单只插入一份快照，重放不会生成新快照。原有长期会员未变更时也要留证。企业充值、认证费退款和提现继续使用各自的规则。

## 发布前的独立迁移

1. 在本地隔离环境用生产同构空库先演练。确认目标库、备份和回退负责人。发布时先单独执行 [建表脚本](../sql/manual/recharge_membership_snapshots_v1_up.sql)，再切换应用。该脚本只建新表，不修改会员、订单或历史下载资格。严禁自动补录历史快照。
2. 在新连接执行下列检查。核对 InnoDB、订单主键、订单号唯一约束、用户与原始来源联合索引、凭据正文和 32 字节摘要。若已存在同名表，仍要检查实际结构。
3. 按既有流程部署配套后端和管理端。新版本接管后，在已授权的验证环境核实一笔新充值恰有一份快照。回执重放后余额、流水和快照数量均不增加。生产环境的真实支付、退款和写入需另行授权。
4. 代码回退时保留快照。仅在新版本已停用且写入者已退出后，才可考虑执行 [空表回退脚本](../sql/manual/recharge_membership_snapshots_v1_down.sql)。应在独立、同一个连接中依次执行整个脚本并在首个错误处停止和断开连接。脚本在检查前取得写锁，直至删除空表或判定留存。已有凭据时返回 `retained_nonempty`，不会删除数据。建表可重跑，仍有凭据时须核对条数与摘要。没有变更凭据的旧应用无法精确撤销新会员，回退窗口内须暂停主动退款并核对在途回执。
5. 上述两个脚本放在 `sql/manual`，均不经过启动迁移或带事务标记的通用迁移命令。不要在包含业务写入的会话中执行 DDL。历史下载冻结另见[历史下载权益](LEGACY_DOWNLOAD_ENTITLEMENTS.md)，独立建表不触发重新冻结。

```sql
SHOW CREATE TABLE recharge_membership_snapshots;
SHOW INDEX FROM recharge_membership_snapshots;
SELECT COUNT(*) AS snapshots,
       COALESCE(SUM(snapshot_sha256 <> UNHEX(SHA2(snapshot_payload, 256))),0) AS damaged
FROM recharge_membership_snapshots;
```

## 退款边界

- 只接受已核实、与业务相符的渠道成功回执。受理、超时、支付单查询及不匹配回执不能单独结案。用户的余额预扣、原请求和退款号复用原有规则。
- 缺表、读写失败或必需的待核工单无法创建时，结算事务整体回滚。已固定的成功回执可用于恢复重放。安装了表但找不到某张旧单的快照时，保留当前权益，建立人工复核工单，不按历史到期日猜测方案。
- 预览和到账回调调用同一套判断。回调按订单、当前会员加锁，重新核对订单、用户、充值金额、灵石、来源、方案、状态、下载开关、授予时间、有效期和原到期时间。会员行的更新时间可因前一次正常恢复而变化。行标识、创建时间和实际权益必须一致。
- 首次授予且没有其他资格时，将该笔授予置为已撤销。若授予前已有托管记录，精确恢复原状态和权限，包括已停用或禁下载的状态。若当时只有历史下载凭据，删除本次生成且仍完全匹配的托管行，后续读取仍要按历史来源单当前状态核对。永久会员未发生变更时保留原资格。
- 多笔续费按每笔快照衔接。较早一笔先退时不覆盖后续有效授予。后续也退款时，只有已退前序的真实快照、订单和相邻权益完整匹配才跳过该前序。前序身份不明、人工修改或存在其他依赖时转人工。旧单的 `prev_expired_at` 不能单独授权恢复。
- 快照包含原始订单与前序订单据以核验的身份、金额和通道，以及会员变更前后值。应用只追加。SHA-256 用于发现意外损坏，不能替代渠道验签或数据库访问控制。

## 管理端预览和审核队列

`GET /management/virtualpay/orders/:id/refund-preview` 继续返回原价、经核实的实付与优惠金额及灵石。保留原确认金额和退款号参数。预览不锁定未来权益，执行结算时仍会在原事务内重查。以下是预览的会员字段示例。

```json
{
  "membership_recover_plan": "manual_review",
  "membership_review_reason": "membership_snapshot_missing",
  "membership": {
    "plan_title": "历史会员",
    "source_order_no": "example-order",
    "recover_plan": "manual_review",
    "review_reason": "membership_snapshot_missing",
    "recover_detail": "权益凭据不足或现值已变化，退款不自动改动会员，转人工核对"
  }
}
```

没有当前会员时省略 `membership` 对象。仍可通过顶层字段表达缺证待核。存在会员对象时内外两处计划和原因一致。没有审核原因时预览不返回原因字段。

| 计划 | 结算动作 |
|---|---|
| `revoke` | 撤销已核验的首次授予 |
| `restored_prev` | 恢复已核验的原资格 |
| `unchanged` | 原本已有长期资格且本单未改变它 |
| `manual_review` | 保留现值并转人工 |
| `skipped_superseded` | 另有有效授予，保留现值并转人工 |
| `none` | 兼容旧版无会员计划的预览 |

| 审核原因 | 核查内容 |
|---|---|
| `membership_snapshot_missing` | 历史单缺少逐单快照 |
| `membership_snapshot_mismatch` | 原凭据损坏或与订单不符 |
| `membership_changed` | 会员现值或来源发生变化，核对人工调整 |
| `membership_superseded` | 存在其他有效的后续授予或依赖 |
| `membership_previous_unverified` | 前序订单状态、归属或快照不能完整衔接 |
| `refund_after_release` | 原申请已释放灵石，后续又收到成功退款回执 |

工单类型为 `order`，优先级为 `high`，来源编号为原商户订单号。所有系统工单载荷都包含 `order_no` 和整数 `user_id`。管理端以商户订单号找到原订单，复核前先对照来源与用户。

| 来源 | 订单与回执状态 | 人工处理 |
|---|---|---|
| `membership_refund` | 主动退款或历史本地退款的匹配成功回执已结算，订单为 `refunded` | 载荷带 `review_reason`，只核对会员，禁止重复退款或扣减灵石 |
| `external_refund` | 外部整笔退款已核实，订单为 `refunded` | 载荷另有 `stones`、`refund_fee_fen`。核对未自动回收的原充值。有会员问题时在同一工单带上审核原因 |
| `external_refund` 且原因为 `refund_after_release` | 原申请为 `released`，订单仍为 `success`，新回执已固定、未结案 | 保留原失败证据，不自动扣回或再次退款。核对两笔退款号、微信流水、余额与权益，原申请不得再发 |

关闭工单本身不会改账或改会员。需要修正时另行核准具体订单、证据和调整方案。本文不包含生产数据修复指令。
