-- Manual only, after template_rank_pages_up.sql. Both live public indexes
-- start with status. Keep an ownership marker in the same atomic ALTER.
ALTER TABLE templates
  DROP INDEX idx_status,
  DROP INDEX idx_public_download_rank,
  ADD INDEX idx_public_download_rank (status, publish_scope DESC, download_count DESC, created_at DESC, id DESC)
    COMMENT 'template_rank_prefix_v1',
  ALGORITHM=INPLACE, LOCK=NONE;
