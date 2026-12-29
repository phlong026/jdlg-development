-- 仅已有 history_cursor 的旧库执行一次。保留上次确认的客户 ID、摘要、游标及重试信息。
ALTER TABLE customer_lead_crm_delivery
 ADD COLUMN source_revision BIGINT NOT NULL DEFAULT 0,
 ADD COLUMN pending_hash VARCHAR(64) NOT NULL DEFAULT '',
 ADD COLUMN pending_source_hash VARCHAR(64) NOT NULL DEFAULT '';
