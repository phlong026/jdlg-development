#!/usr/bin/env bash
# Isolated MySQL 8 regression. Run inside the disposable database container.
set -euo pipefail
cd "$(dirname "$0")/.."
schema="jdlg_rank_writes_test_$$_${RANDOM}"
mysql_local() {
  mysql --no-defaults --protocol=TCP --host=127.0.0.1 --port="${JDLG_RANK_TEST_PORT:-3306}" --user=root --batch "$@"
}
mysql_local -e "CREATE DATABASE $schema CHARACTER SET utf8mb4"
trap 'mysql_local -e "DROP DATABASE $schema"' EXIT
{
  cat <<'SQL'
CREATE TABLE templates (
  id BIGINT UNSIGNED PRIMARY KEY,
  main_tab VARCHAR(64), status VARCHAR(32) NOT NULL, publish_scope VARCHAR(32) NOT NULL,
  like_count BIGINT UNSIGNED NOT NULL, download_count BIGINT UNSIGNED NOT NULL,
  created_at TIMESTAMP NOT NULL, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  INDEX idx_status(status),
  INDEX idx_public_download_rank(status,publish_scope,download_count,created_at,id),
  INDEX idx_public_tab_rank(main_tab,status,publish_scope,like_count DESC,created_at DESC,id DESC)
) ENGINE=InnoDB;
CREATE TEMPORARY TABLE assertions(ok TINYINT NOT NULL CHECK(ok=1));
INSERT INTO templates
WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<502)
SELECT n,'home',IF(n=502,'draft','published'),IF(n=501,'homepage_only','square'),n,n,
       '2026-01-01','2026-01-01' FROM seq;
SQL
  cat sql/template_rank_pages_up.sql sql/template_rank_prefix_up.sql
  cat <<'SQL'
INSERT INTO assertions SELECT COUNT(*)=0 FROM information_schema.statistics
 WHERE table_schema=DATABASE() AND table_name='templates' AND index_name='idx_status';
START TRANSACTION;
UPDATE templates SET like_count=like_count+1 WHERE id BETWEEN 1 AND 500;
INSERT INTO assertions SELECT ROW_COUNT()=500;
INSERT INTO assertions SELECT COUNT(*)=502 AND SUM(like_count=id+(id<=500) AND download_count=id)=502 FROM templates;
INSERT INTO assertions SELECT (SELECT id=500 AND like_count=501 FROM templates FORCE INDEX(idx_public_tab_rank)
 WHERE main_tab='home' AND status='published' AND publish_scope='square'
 ORDER BY like_count DESC,created_at DESC,id DESC LIMIT 1);
ROLLBACK;
START TRANSACTION;
INSERT INTO templates (id,main_tab,status,publish_scope,like_count,download_count,created_at,updated_at)
 SELECT id+5000,main_tab,status,publish_scope,like_count,download_count,created_at,updated_at
 FROM templates WHERE id BETWEEN 1 AND 500;
INSERT INTO assertions SELECT ROW_COUNT()=500;
INSERT INTO assertions SELECT COUNT(*)=500 AND SUM(like_count=id-5000 AND download_count=id-5000)=500 FROM templates WHERE id>5000;
INSERT INTO assertions SELECT (SELECT id=5500 FROM templates FORCE INDEX(idx_public_download_rank)
 WHERE status='published' AND publish_scope='square' ORDER BY download_count DESC,created_at DESC,id DESC LIMIT 1);
ROLLBACK;
SQL
  cat sql/template_rank_prefix_down.sql sql/template_rank_pages_down.sql
  cat <<'SQL'
INSERT INTO assertions SELECT COUNT(*)=1 AND SUM(column_name='status' AND is_visible='YES')=1
 FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='templates' AND index_name='idx_status';
INSERT INTO assertions SELECT COUNT(*)=502 AND SUM(like_count=id AND download_count=id AND updated_at='2026-01-01')=502 FROM templates;
SELECT '500 updated, 500 inserted, counters and timestamps restored';
SQL
} | mysql_local "$schema"
