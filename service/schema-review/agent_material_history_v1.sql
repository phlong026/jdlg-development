CREATE TABLE IF NOT EXISTS agent_material_version_owner (
  user_id BIGINT UNSIGNED NOT NULL PRIMARY KEY
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS agent_material_versions (
  user_id BIGINT UNSIGNED NOT NULL,
  conversation_id BIGINT UNSIGNED NOT NULL,
  version_no INT UNSIGNED NOT NULL,
  request_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  command_sha CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  source_sha CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  pdf_sha CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  object_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  pdf_bytes INT UNSIGNED NOT NULL,
  manifest JSON NOT NULL,
  ready TINYINT(1) NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (user_id, conversation_id, version_no),
  UNIQUE KEY uk_material_version_request (user_id, conversation_id, request_id),
  UNIQUE KEY uk_material_version_object (object_id),
  KEY idx_material_version_list (user_id, conversation_id, ready, version_no),
  CONSTRAINT ck_material_version_size CHECK (pdf_bytes BETWEEN 1 AND 12582912)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
