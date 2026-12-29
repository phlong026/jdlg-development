-- Opaque, tenant-scoped evidence only. No visitor, delivery or notification IDs.
CREATE TABLE IF NOT EXISTS mini_notification_erased_evidence (
 tenant_id VARCHAR(64) NOT NULL,
 attempt_hash CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 provider_hash CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NULL,
 dispatch_state VARCHAR(16) NOT NULL,
 receipt_result VARCHAR(16) NOT NULL DEFAULT '',
 receipt_at DATETIME(6) NULL,
 created_at DATETIME(6) NOT NULL,
 PRIMARY KEY(tenant_id,attempt_hash),
 INDEX erased_provider(tenant_id,provider_hash),
 INDEX erased_retention(tenant_id,created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
