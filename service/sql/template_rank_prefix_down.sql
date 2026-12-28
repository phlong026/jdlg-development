-- Restore the standalone prefix and the original untagged download index.
ALTER TABLE templates
  ADD INDEX idx_status (status),
  DROP INDEX idx_public_download_rank,
  ADD INDEX idx_public_download_rank (status, publish_scope, download_count, created_at, id),
  ALGORITHM=INPLACE, LOCK=NONE;
