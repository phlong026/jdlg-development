-- The previous application version does not query this additive table.
-- Retain the table and recorded likes across rollback and re-upgrade.
SELECT 'template_explicit_likes retained' AS rollback_status;
