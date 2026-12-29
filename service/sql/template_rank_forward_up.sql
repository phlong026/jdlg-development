-- Manual conversion of the legacy key with a standalone status index.
ALTER TABLE templates
  DROP INDEX idx_public_download_rank,
  ADD INDEX idx_public_download_rank (status, publish_scope, download_count DESC, created_at DESC, id DESC)
    COMMENT 'template_rank_forward_v1',
  ALGORITHM=INPLACE, LOCK=NONE;
