-- Keep the existing status prefix consolidated. Track both ownerships.
ALTER TABLE templates
  DROP INDEX idx_public_download_rank,
  ADD INDEX idx_public_download_rank (status, publish_scope DESC, download_count DESC, created_at DESC, id DESC)
    COMMENT 'template_rank_prefix_forward_v1',
  ALGORITHM=INPLACE, LOCK=NONE;
