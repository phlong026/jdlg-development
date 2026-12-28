-- Explicit migration only. Run through the schema runner for live-key checks.
ALTER TABLE templates
  DROP INDEX idx_public_tab_rank,
  ADD INDEX idx_public_tab_rank
    (main_tab, status, publish_scope, like_count DESC, created_at DESC, id DESC),
  DROP INDEX idx_public_latest,
  ALGORITHM=INPLACE, LOCK=NONE;
