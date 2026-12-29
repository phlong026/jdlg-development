# Seedream 原生批量回执与对账

## 迁移次序

全新库由 [回执建表定义](../model/image_attempt_schema.sql) 创建可空的 `batch_slots TINYINT UNSIGNED`。旧表在启动时保持原样。请在切换应用程序前单独执行 [升级 SQL](../sql/manual/image_attempt_batch_slots_up.sql)，验证完成后再切换。旧应用能继续读取新表。没有该列时，新版允许查看既有回执，涉及回执写入和对账的操作会停止。此时应先完成迁移，禁止通过重发生成请求恢复。

1. 核对目标库、备份和应用版本，记录原始行数、请求号唯一索引、各状态数量及实付金额。确认 `ai_image_attempts` 是 InnoDB 表，主键为 `(task_no, slot, attempt)`，`uq_image_request` 是只含 `request_id` 的唯一索引，`request_id` 使用 `ascii_bin`。不符合时暂停核查。
2. 在独立 MySQL 会话执行整个升级文件，客户端遇错立即退出。不要通过启动时的通用事务迁移器加载。脚本只为缺列的旧表追加可空列，已有同名但定义不兼容的列会触发保护。脚本不写业务行。
3. 新列使用 `ALGORITHM=INSTANT`，元数据锁等待上限 5 秒。数据库拒绝该算法或出现锁等待超时时，退出会话并保留旧应用，核对数据库版本、表结构和长事务。不要移除算法限制后直接重试。可参考 [MySQL 在线 DDL](https://dev.mysql.com/doc/refman/8.4/en/innodb-online-ddl-operations.html)。
4. 复核原有列和索引。旧记录的 `batch_slots` 均应为 NULL。首次新增的关联只来源于新版程序亲自发起的原生批量请求。迁移本身不需要实际调用供应商。

可在升级前和升级后分别执行以下只读查询，最后一条仅适用于升级后。若有业务并发写入，请使用相同的截断时间或稳定的只读快照对比历史数据。

```sql
SHOW CREATE TABLE ai_image_attempts;
SHOW INDEX FROM ai_image_attempts;
SELECT state, COUNT(*) AS slots, COUNT(request_id) AS request_ids,
       COUNT(actual_usd) AS billed_rows, SUM(actual_usd) AS actual_usd
FROM ai_image_attempts GROUP BY state ORDER BY state;
SELECT batch_slots, COUNT(*) AS slots
FROM ai_image_attempts GROUP BY batch_slots ORDER BY batch_slots;
```

## 批次归属

每个请求仍有一个真实上游请求号。原生批量的所有槽位使用同一任务号、尝试序号、模型和槽位集合。只有本次真实 POST 中的最小原始槽号保存请求号和整单实付。其余槽位不会伪造请求号，也不填写虚构的零元金额。

| batch_slots | 同一 POST 包含的原始槽号 |
| --- | --- |
| NULL | 单张、独立并行请求，或者没有批次证明的历史记录 |
| 3 | 1 和 2 |
| 5 | 1 和 3 |
| 6 | 2 和 3 |
| 7 | 1、2 和 3 |

- 一次原生批量最多三张。备用线路承接部分槽位时，沿用原编号。普通任务最多四次尝试，助手保持原单发规则。默认固定线路不会因此切换供应商。
- 发送前在事务中预留本批全部槽位。收到结果后在另一个事务中完成整批回执，任一成员落账失败则全部待核。数据库事务不跨网络调用。已保存的图片保留，受理结果不明确的槽位不会再次提交。
- 后台逐图数据的 `reconciled` 表示该行已登记核账时间，`actual_usd` 表示这行实际承载的金额。其余已核账槽位的 `actual_usd` 仍为 NULL。统计按槽计算核账覆盖，费用只汇总承载金额的行。对账不会自动修改任务状态、用户钱包或交付结果。
- `batch_slots` 为空时，只匹配具有该请求号的单行。严禁依据相邻槽位、时间或同一模型猜测旧单归属。未能精确关联的历史记录保留待核。

## 核账和异常处理

使用 [对账命令](../cmd/image_reconcile/main.go) 前必须取得已核实的供应商账单及对应写入授权。输入 CSV 表头为 `request_id,model,usd_micros`，金额是整数微美元。命令必须显式指定 `-apply`。文件按行处理，每行独立提交，后续行失败不会回滚前面已完成的对账。相同请求号、模型和金额可重复校验，已登记金额不可更改。

核账锁定原始任务及槽位，核实完整成员、模型、尝试序号、请求号和已完成回执。组内证据冲突、号缺失、报价数量不足、账单金额不一致等情况均停止写入。确认正额费用时同批所有成员均禁止补发。零额账单也不能授权自动重试不明结果，更不能重发已交付的图片。

## 回滚

优先回滚应用版本并保留新列。旧程序无法按同一张账单识别所有成员，回滚期间暂停对新批次进行旧版手工补发或重新对账，保留原记录交由支持批次关联的版本复核。

只有所有新版写入者已经停止、明确需要恢复表结构且没有任何批次证据时，才可在维护窗口用独立会话执行 [回滚 SQL](../sql/manual/image_attempt_batch_slots_down.sql)。脚本使用 [表写锁](https://dev.mysql.com/doc/refman/8.4/en/lock-tables.html) 覆盖检查和删除之间的间隙。检查期间会阻塞此表读写，先确认没有长事务。出现任何错误都应立即关闭该会话，释放锁。

如果有任意非空标记或列结构冲突，脚本会触发 `image_batch_evidence_blocks_rollback` 保护，保留整列。不得清空标记、强制删列或删除回执。索引、钱包及业务任务不在本次回滚范围内。
