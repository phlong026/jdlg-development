-- Private, resumable page-book publication receipts. Manual migration only.
-- Additive and replayable. The PDF object has already been written to private
-- storage when the row is registered; this table binds it to one owned Run.

CREATE TABLE IF NOT EXISTS agent_page_book_editions (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  edition_key CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  conversation_id BIGINT UNSIGNED NOT NULL,
  run_id BIGINT UNSIGNED NOT NULL,
  user_id BIGINT UNSIGNED NOT NULL,
  version_no INT UNSIGNED NOT NULL,
  title VARCHAR(255) NOT NULL,
  object_key VARCHAR(512) NOT NULL,
  object_size BIGINT UNSIGNED NOT NULL,
  object_sha256 CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  manifest_json MEDIUMTEXT NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  CONSTRAINT chk_agent_page_book_manifest_json CHECK (JSON_VALID(manifest_json)),
  UNIQUE KEY uk_agent_page_book_key (run_id,edition_key),
  UNIQUE KEY uk_agent_page_book_version (run_id,version_no),
  KEY idx_agent_page_book_owner (user_id,conversation_id,run_id,version_no)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
