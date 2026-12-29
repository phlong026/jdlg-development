-- 存量线索回填手机号（配合 PR #16 的"新线索自动补号"，治理上线前遗留的幽灵线索）
-- 仅补业务联系专用授权明确且仍有效的唯一已核实绑定号，禁止导出到 CRM：
--   1) 仅处理 user_id > 0 且 phone 为空（含纯空白）的线索，绝不覆盖已有号码
--   2) 拒绝仅在线联系、用途/版本不匹配、授权已撤回或缺失、身份未核实的记录
--   3) 账号绑定了多个号码时无法判断该用哪个，跳过并在预览中列出，交人工处理
--   4) 号码不是 11 位大陆手机号格式的跳过，避免把脏数据写进销售的拨号入口
--   5) 保持 updated_at 不变：超时口径对"从未排期"的线索以 updated_at 起算 48h，
--      回填若刷新 updated_at 会让这批线索的超时计时被重置
--
-- 用法（务必按顺序）：
--   第一步  只执行「一、预览」，核对数量与样本，全程只读
--   第二步  执行「二、回填」：默认以 ROLLBACK 结尾（dry-run），只看 ROW_COUNT 与结果
--   第三步  确认无误后，把末尾 ROLLBACK 改成 COMMIT 再执行一次
--   回滚    见「三、回滚」，依赖回填时写入的备份表
--
-- 重要：必须用 MySQL 客户端（mysql / Navicat 等）在同一会话里人工分步执行。
--       本文件会被 go:embed 打进服务二进制、出现在 `service migrate --list` 里，
--       但不要用 `service migrate` 执行：它按"整文件只跑一次"登记，且在一个事务里跑完全部语句，
--       与"先预览、再 dry-run、再 COMMIT"的两步流程冲突（dry-run 一跑就会被标记为已执行）。
--       它也不在启动自动迁移白名单(autoStartupMigrations)内，合并上线不会触发它。
--
-- 注意：本脚本会创建一张备份表 customer_leads_phone_backfill_bak_v2（DDL，不随事务回滚），
--       使用独立 v2 表保留来源和授权版本。旧备份不混用，归档后再开新批次。

-- =====================================================================
-- 一、预览（只读）
-- =====================================================================

-- 候选集：与回填使用同一份定义，保证"预览什么就回填什么"
DROP TEMPORARY TABLE IF EXISTS tmp_lead_phone_candidates;
CREATE TEMPORARY TABLE tmp_lead_phone_candidates AS
SELECT l.id AS lead_id, l.user_id, l.phone AS old_phone, l.phone_source AS old_source,
       l.phone_consent_revision AS old_revision, i.identity_key AS new_phone, bc.revision, i.id AS identity_id
FROM customer_leads l
JOIN business_contact_consents bc ON bc.user_id=l.user_id
JOIN user_identities i ON i.user_id=l.user_id AND i.identity_type='phone'
WHERE l.user_id > 0 AND TRIM(l.phone) = '' AND l.phone_source IN ('none','legacy_unknown')
  AND bc.accepted=1 AND bc.revision>0
  AND BINARY bc.purpose='use_bound_phone_for_business_contact' AND BINARY bc.consent_version='phone_contact_v1'
  AND i.verified_at IS NOT NULL AND CHAR_LENGTH(i.identity_key)=11 AND i.identity_key REGEXP '^1[3-9][0-9]{9}$'
  AND NOT EXISTS (SELECT 1 FROM user_identities j WHERE j.user_id=l.user_id AND j.identity_type='phone' AND j.id<>i.id);

-- 1. 总览：无号码线索共多少，其中能补多少、补不了的原因分布
SELECT
    COUNT(*)                                                        AS empty_phone_leads,
    SUM(c.lead_id IS NOT NULL)                                      AS will_backfill,
    SUM(l.user_id = 0)                                              AS skip_anonymous_user,
    SUM(l.user_id > 0 AND c.lead_id IS NULL
        AND NOT EXISTS (SELECT 1 FROM user_identities i
                        WHERE i.user_id = l.user_id AND i.identity_type = 'phone'))
                                                                    AS skip_no_bound_phone,
    SUM(l.user_id > 0 AND c.lead_id IS NULL
        AND (SELECT COUNT(*) FROM user_identities i
             WHERE i.user_id = l.user_id AND i.identity_type = 'phone') > 1)
                                                                    AS skip_multi_phone,
    SUM(l.user_id > 0 AND c.lead_id IS NULL
        AND (SELECT COUNT(*) FROM user_identities i
             WHERE i.user_id = l.user_id AND i.identity_type = 'phone') = 1)
                                                                    AS skip_format_identity_or_consent
FROM customer_leads l
LEFT JOIN tmp_lead_phone_candidates c ON c.lead_id = l.id
WHERE TRIM(l.phone) = '';

-- 2. 将被回填的线索明细（号码脱敏展示：前 3 位 + **** + 后 4 位）
SELECT l.id AS lead_id, l.user_id, l.status, l.created_at,
       CONCAT(LEFT(c.new_phone, 3), '****', RIGHT(c.new_phone, 4)) AS new_phone_masked
FROM tmp_lead_phone_candidates c
JOIN customer_leads l ON l.id = c.lead_id
ORDER BY l.id;

-- 3. 需人工处理：账号绑定了多个号码，脚本不替人选
SELECT l.id AS lead_id, l.user_id, l.status, COUNT(i.id) AS bound_phone_count
FROM customer_leads l
JOIN user_identities i ON i.user_id = l.user_id AND i.identity_type = 'phone'
WHERE TRIM(l.phone) = '' AND l.user_id > 0
GROUP BY l.id, l.user_id, l.status
HAVING COUNT(i.id) > 1
ORDER BY l.id;

-- 4. 补不了的存量：账号没绑过手机号，也没有微信/企微联系方式（真正的"幽灵线索"）
SELECT l.id AS lead_id, l.user_id, l.status, l.created_at
FROM customer_leads l
WHERE TRIM(l.phone) = ''
  AND TRIM(l.wechat) = ''
  AND TRIM(l.enterprise_wechat_contact) = ''
  AND l.id NOT IN (SELECT lead_id FROM tmp_lead_phone_candidates)
ORDER BY l.id;

-- =====================================================================
-- 二、回填（默认 dry-run：末尾为 ROLLBACK）
-- =====================================================================

CREATE TABLE IF NOT EXISTS customer_leads_phone_backfill_bak_v2 (
    batch_id      CHAR(36) NOT NULL,
    lead_id       BIGINT UNSIGNED NOT NULL,
    user_id       BIGINT UNSIGNED NOT NULL,
    old_source    VARCHAR(32) NOT NULL,
    old_revision  BIGINT UNSIGNED NOT NULL,
    revision      BIGINT UNSIGNED NOT NULL,
    old_phone     VARCHAR(32) NOT NULL,
    new_phone     VARCHAR(32) NOT NULL,
    backfilled_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    reverted_at   DATETIME NULL,
    PRIMARY KEY(batch_id,lead_id), KEY active_lead(lead_id,reverted_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- 和授权撤回使用同一行锁；同时锁定账号全部号码及间隙，防止预览后多绑或换号。
SET TRANSACTION ISOLATION LEVEL REPEATABLE READ;
START TRANSACTION;
SET @phone_batch_id=UUID();
SELECT i.id FROM tmp_lead_phone_candidates c
JOIN user_identities i ON i.user_id=c.user_id AND i.identity_type='phone' FOR UPDATE;
SELECT bc.user_id FROM tmp_lead_phone_candidates c
JOIN business_contact_consents bc ON bc.user_id=c.user_id FOR UPDATE;


-- 预览后被改动的候选整行跳过。已备份的线索不以另一份授权覆盖首批回滚依据。
DROP TEMPORARY TABLE IF EXISTS tmp_lead_phone_ready;
CREATE TEMPORARY TABLE tmp_lead_phone_ready LIKE tmp_lead_phone_candidates;
INSERT INTO tmp_lead_phone_ready
SELECT c.* FROM tmp_lead_phone_candidates c
JOIN customer_leads l ON l.id=c.lead_id AND l.user_id=c.user_id
JOIN business_contact_consents bc ON bc.user_id=c.user_id
JOIN user_identities i ON i.id=c.identity_id AND i.user_id=c.user_id AND i.identity_type='phone'
LEFT JOIN customer_leads_phone_backfill_bak_v2 b ON b.lead_id=c.lead_id AND b.reverted_at IS NULL
WHERE b.lead_id IS NULL AND BINARY l.phone=BINARY c.old_phone
  AND BINARY l.phone_source=BINARY c.old_source AND l.phone_consent_revision=c.old_revision
  AND bc.accepted=1 AND bc.revision=c.revision AND bc.revision>0
  AND BINARY bc.purpose='use_bound_phone_for_business_contact' AND BINARY bc.consent_version='phone_contact_v1'
  AND i.verified_at IS NOT NULL AND BINARY i.identity_key=BINARY c.new_phone
  AND NOT EXISTS (SELECT 1 FROM user_identities j WHERE j.user_id=c.user_id AND j.identity_type='phone' AND j.id<>i.id)
FOR UPDATE;

INSERT INTO customer_leads_phone_backfill_bak_v2 (batch_id,lead_id,user_id,old_phone,new_phone,old_source,old_revision,revision)
SELECT @phone_batch_id,lead_id,user_id,old_phone,new_phone,old_source,old_revision,revision FROM tmp_lead_phone_ready;

UPDATE customer_leads l JOIN tmp_lead_phone_ready c ON c.lead_id=l.id
SET l.phone=c.new_phone, l.phone_source='account_bound', l.phone_consent_revision=c.revision,
    l.updated_at=l.updated_at;

SELECT ROW_COUNT() AS backfilled_rows, @phone_batch_id AS phone_batch_id;

-- 校验：仍为空的候选需重新预览，检查授权、人工改动及旧备份
SELECT COUNT(*) AS candidates_still_empty
FROM customer_leads l
JOIN tmp_lead_phone_candidates c ON c.lead_id = l.id
WHERE TRIM(l.phone) = '';

-- 校验：回填后剩余无号码线索数（对比预览第 1 项）
SELECT COUNT(*) AS remaining_empty_phone_leads
FROM customer_leads
WHERE TRIM(phone) = '';

-- dry-run：撤销本事务。确认无误后，把下一行改成 COMMIT; 再执行第二部分
ROLLBACK;

-- =====================================================================
-- 三、回滚（仅在已 COMMIT 且需要撤销时执行）
-- 只还原"现在仍等于回填值"的行，避免覆盖回填后客户或销售的手工修改
-- =====================================================================
-- 仅将下方 NULL 替换为已批准的本次批号（带引号），空批号不处理任何行。
-- START TRANSACTION;
-- SET @restore_batch_id = NULL;
-- UPDATE customer_leads l
-- JOIN customer_leads_phone_backfill_bak_v2 b ON b.lead_id = l.id
-- SET l.phone = b.old_phone, l.phone_source=b.old_source, l.phone_consent_revision=b.old_revision,
--     l.updated_at = l.updated_at, b.reverted_at=NOW()
-- WHERE b.batch_id=@restore_batch_id AND b.reverted_at IS NULL AND l.user_id=b.user_id AND BINARY l.phone=BINARY b.new_phone
--   AND l.phone_source='account_bound' AND l.phone_consent_revision=b.revision;
-- SELECT ROW_COUNT() AS changed_lead_and_backup_rows;
-- COMMIT;
