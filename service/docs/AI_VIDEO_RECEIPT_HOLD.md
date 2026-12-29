# 视频工作台超长受理号核验

供应商适配层按字节接受最长 256 的非空受理号。正常任务和人工补录仍限 191 字节。超过 256 字节或全为空白的响应继续按受理结果未知处理。

工作进程收到 192 至 256 字节的有效受理号后，把任务冻结为 `uncertain`，错误码为 `external_id_too_long`。它使用原有提交租约，在同一事务中向 `ai_video_studio_reconciliations` 写入 `hold_oversized_external_id`。机器身份为 `actor_id=0` 和 `actor_name=studio_worker`，人工接口仍要求正数操作人编号。两个 `external_id` 字段保留空值，原始字节使用 Base64 完整写入 `evidence`，包括可能存在的尾空格。

冻结后保留原预扣和并发占位，不重发、不轮询、不结算、不退款。普通补录和确认未受理操作均无法覆盖机器记录。数据库写入重试只重放本地事务。重复确认时须核对同一用户、批次、任务、冻结状态和原始受理号。

## 只读核验

使用授权只读账号，绑定内部任务编号和独立取得的供应商受理号原始字节。核对结果只显示长度与是否完全匹配。Base64 可以还原原文，禁止向日志或工单粘贴证据字段。

```sql
SELECT t.status, t.error_code, r.created_at,
       OCTET_LENGTH(FROM_BASE64(r.evidence)) AS receipt_bytes,
       FROM_BASE64(r.evidence) = CAST(? AS BINARY) AS exact_match
FROM ai_video_studio_tasks AS t
JOIN ai_video_studio_reconciliations AS r ON r.task_id = t.id
WHERE t.id = ? AND t.status = 'uncertain' AND t.error_code = 'external_id_too_long'
  AND t.external_id = '' AND r.external_id = ''
  AND r.action = 'hold_oversized_external_id' AND r.actor_id = 0 AND r.actor_name = 'studio_worker';
```

第一个参数为供应商受理号，第二个为内部任务编号。对不上、无记录或供应商结果不明时保留冻结。结果一致也只证明身份匹配，资金处理仍需另行核对供应商受理、交付和费用明细并审批。历史已丢失的受理号无法由本次修改恢复。

## 回退

无需迁移或回填。保留冻结状态、预扣和全部对账记录。回退前暂停新任务提交，确认目标版本仍会拒绝与机器记录冲突的人工决定，并且不会重新领取无可用受理号的待核任务。旧版本可能再次丢弃新的超长受理号，未核实前保持相关任务处理暂停。
