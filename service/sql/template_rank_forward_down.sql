-- Only the matching explicit conversion may restore the ascending key.
ALTER TABLE templates
  DROP INDEX idx_public_download_rank,
  ADD INDEX idx_public_download_rank (status, publish_scope, download_count, created_at, id),
  ALGORITHM=INPLACE, LOCK=NONE;
