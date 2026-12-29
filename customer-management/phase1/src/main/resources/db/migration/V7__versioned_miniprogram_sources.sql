-- The revision belongs to an immutable source, not its current (possibly merged) customer.
ALTER TABLE crm_source ADD COLUMN sourceRevision BIGINT NOT NULL DEFAULT 0;
ALTER TABLE crm_source ADD COLUMN sourceFingerprint VARCHAR(64);
ALTER TABLE crm_source ADD COLUMN intent VARCHAR(12);
ALTER TABLE crm_source ADD COLUMN identityType VARCHAR(32);
ALTER TABLE crm_source ADD COLUMN importedPhone BOOLEAN NOT NULL DEFAULT FALSE;
CREATE INDEX idx_source_origin_kind ON crm_source(originCustomerId,kind);
ALTER TABLE crm_customer ADD COLUMN contactSource VARCHAR(160);
ALTER TABLE crm_customer ADD COLUMN profileSource VARCHAR(160);

-- Keep only unambiguous origin links. A completed report always records
-- buildingArea, even when a shared number or merge clears phoneKey. Preserve
-- the entire edited field set, including intentionally empty or equal values.
UPDATE crm_customer SET contactSource=(
 SELECT CASE WHEN COUNT(*)=1 THEN MIN(s.id) END FROM crm_source s
 WHERE s.originCustomerId=crm_customer.id AND s.kind='miniprogram'
) WHERE addedTimeSource='miniprogram' AND buildingArea IS NULL AND phoneKey IS NULL;
UPDATE crm_customer SET profileSource=(
 SELECT CASE WHEN COUNT(*)=1 THEN MIN(s.id) END FROM crm_source s
 WHERE s.originCustomerId=crm_customer.id AND s.kind='miniprogram'
) WHERE addedTimeSource='miniprogram'
 AND NOT EXISTS (SELECT 1 FROM crm_followup f WHERE f.customerId=crm_customer.id AND f.kind='profile');
UPDATE crm_source SET importedPhone=TRUE
 WHERE kind='archive' AND phone<>'' AND EXISTS
 (SELECT 1 FROM crm_customer c WHERE c.id=crm_source.originCustomerId AND c.contactSource IS NOT NULL);

-- An old receiver may already have cleared the source snapshot while leaving
-- the imported copy readable. Never wait for another replay to clear those.
UPDATE crm_customer SET phone=''
 WHERE contactSource IS NOT NULL AND EXISTS
 (SELECT 1 FROM crm_source s WHERE s.id=crm_customer.contactSource AND COALESCE(TRIM(s.phone),'')='');
UPDATE crm_source SET phone='',importedPhone=FALSE
 WHERE kind='archive' AND importedPhone=TRUE AND EXISTS
 (SELECT 1 FROM crm_customer c WHERE c.id=crm_source.originCustomerId AND c.contactSource IS NOT NULL AND c.phone='');
