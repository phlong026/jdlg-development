-- Restore the original prefix marker together with the ascending key.
ALTER TABLE templates
  DROP INDEX idx_public_download_rank,
  ADD INDEX idx_public_download_rank (status, publish_scope, download_count, created_at, id)
    COMMENT 'template_rank_prefix_v1',
  ALGORITHM=INPLACE, LOCK=NONE;
