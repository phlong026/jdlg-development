-- Explicit migration only. Run through the schema runner for live-key checks.
ALTER TABLE templates
  DROP INDEX idx_public_tab_rank,
  ADD INDEX idx_public_tab_rank
    (main_tab, status, publish_scope, like_count DESC, created_at DESC, id DESC) COMMENT 'MERGE_THRESHOLD=10',
  ADD INDEX idx_public_latest (status, publish_scope, created_at, id) COMMENT 'template_rank_pages_v1',
  ALGORITHM=INPLACE, LOCK=NONE;
