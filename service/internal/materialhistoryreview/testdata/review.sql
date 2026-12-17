-- Synthetic MySQL 8.4 only, not an app migration. Foreign keys deliberately
-- do not touch any deployed table. Separate tenant scope is an assumption.
CREATE TABLE review_context (
  conversation BIGINT UNSIGNED PRIMARY KEY, org BIGINT UNSIGNED NOT NULL, owner BIGINT UNSIGNED NOT NULL,
  active BOOL NOT NULL DEFAULT TRUE, state ENUM('open','archive','deleted') NOT NULL DEFAULT 'open',
  can_save BOOL NOT NULL DEFAULT TRUE, legacy_ok BOOL NOT NULL DEFAULT FALSE,
  original_run ENUM('completed','failed') NOT NULL DEFAULT 'completed',
  tip BIGINT UNSIGNED NOT NULL DEFAULT 0
) ENGINE=InnoDB;
CREATE TABLE review_source (
  conversation BIGINT UNSIGNED NOT NULL, revision BIGINT UNSIGNED NOT NULL,
  readable BOOL NOT NULL DEFAULT TRUE, PRIMARY KEY(conversation, revision),
  FOREIGN KEY (conversation) REFERENCES review_context(conversation)
) ENGINE=InnoDB;
CREATE TABLE review_request (
  conversation BIGINT UNSIGNED NOT NULL, request_id VARBINARY(64) NOT NULL,
  parent BIGINT UNSIGNED NOT NULL, digest BINARY(32) NOT NULL, current_attempt BINARY(16),
  completed_version BIGINT UNSIGNED, PRIMARY KEY(conversation, request_id),
  FOREIGN KEY (conversation) REFERENCES review_context(conversation)
) ENGINE=InnoDB;
CREATE TABLE review_attempt (
  attempt BINARY(16) PRIMARY KEY, conversation BIGINT UNSIGNED NOT NULL, request_id VARBINARY(64) NOT NULL,
  state ENUM('reserved','staged','committed','pending','cleaning','tombstone') NOT NULL,
  due DATETIME(6) NULL, gc_claim BINARY(16), tries BIGINT UNSIGNED NOT NULL DEFAULT 0,
  UNIQUE KEY each_owner (conversation, attempt), KEY cleanup (state,due),
  FOREIGN KEY (conversation,request_id) REFERENCES review_request(conversation,request_id)
) ENGINE=InnoDB;
CREATE TABLE review_version (
  conversation BIGINT UNSIGNED NOT NULL, version_no BIGINT UNSIGNED NOT NULL, document_no BINARY(16) NOT NULL,
  revision BIGINT UNSIGNED NOT NULL, digest BINARY(32) NOT NULL, snapshot JSON, attempt BINARY(16) NOT NULL,
  size_bytes INT UNSIGNED NOT NULL, checksum BINARY(32) NOT NULL, revoked BOOL NOT NULL DEFAULT FALSE,
  PRIMARY KEY(conversation,version_no), UNIQUE KEY doc (document_no), UNIQUE KEY private_file (attempt),
  FOREIGN KEY (conversation,revision) REFERENCES review_source(conversation,revision),
  FOREIGN KEY (conversation,attempt) REFERENCES review_attempt(conversation,attempt)
) ENGINE=InnoDB;
