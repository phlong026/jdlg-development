-- MySQL 8 only. Verify the six-column idx_public_tab_rank is in service first.
-- Replaces two single-column indexes. No application or counter values change.
ALTER TABLE templates
  ADD INDEX idx_public_download_rank (status, publish_scope, download_count DESC, created_at DESC, id DESC),
  DROP INDEX idx_download_count,
  DROP INDEX idx_like_count,
  ALGORITHM=INPLACE, LOCK=NONE;
