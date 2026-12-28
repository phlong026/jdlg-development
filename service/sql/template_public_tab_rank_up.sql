-- MySQL 8. Existing installations only. Inspect SHOW INDEX first.
-- Do not replace an existing index of this name with different columns.
ALTER TABLE templates ADD INDEX idx_public_tab_rank
  (main_tab, status, publish_scope, like_count DESC, created_at DESC, id DESC),
  ALGORITHM=INPLACE, LOCK=NONE;
