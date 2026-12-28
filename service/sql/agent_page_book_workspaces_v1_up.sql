-- Private recovery journal. Deploy before running workspace-aware workers.
-- Never expose this table through the public edition projection.
CREATE TABLE IF NOT EXISTS agent_page_book_workspaces (
    run_id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
    user_id BIGINT UNSIGNED NOT NULL,
    conversation_id BIGINT UNSIGNED NOT NULL,
    generation BIGINT UNSIGNED NOT NULL,
    journal_json MEDIUMTEXT NOT NULL,
    journal_sha256 CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
    CONSTRAINT chk_page_book_journal CHECK (JSON_VALID(journal_json))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
