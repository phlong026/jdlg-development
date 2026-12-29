-- Restore the standalone prefix. Preserve forward traversal on the rebuilt key.
ALTER TABLE templates
  ADD INDEX idx_status (status),
  DROP INDEX idx_public_download_rank,
  ADD INDEX idx_public_download_rank (status, publish_scope, download_count DESC, created_at DESC, id DESC),
  ALGORITHM=INPLACE, LOCK=NONE;
