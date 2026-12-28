-- Restore the exact pre-consolidation keys. Keep idx_public_tab_rank.
ALTER TABLE templates
  ADD INDEX idx_download_count (download_count),
  ADD INDEX idx_like_count (like_count),
  DROP INDEX idx_public_download_rank,
  ALGORITHM=INPLACE, LOCK=NONE;
