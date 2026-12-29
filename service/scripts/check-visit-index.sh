#!/usr/bin/env bash
# MySQL 8.4 disposable schema only. This never uses the application's DSN.
set -euo pipefail
cd "$(dirname "$0")/.."
schema="jdlg_visit_index_test_$$_${RANDOM}"
mysql_local() {
  mysql --no-defaults --protocol=TCP --host=127.0.0.1 --port="${JDLG_VISIT_TEST_PORT:-3306}" --user=root --batch "$@"
}
mysql_local -e "CREATE DATABASE $schema CHARACTER SET utf8mb4"
trap 'mysql_local -e "DROP DATABASE $schema"' EXIT
{
  cat sql/share_tracking_up.sql
  cat <<'SQL'
CREATE TEMPORARY TABLE assertions (ok TINYINT NOT NULL CHECK (ok=1));
INSERT INTO tracking_records(tenant_id,kind,record_id,owner_id,occurred_at,payload)
VALUES ('local','event','a','owner','2026-01-02',JSON_OBJECT('event_type','page_view')),
       ('local','event','b','owner','2026-01-02',JSON_OBJECT('event_type','read')),
       ('local','event','c','owner','2026-01-01',JSON_OBJECT('other',1));
CREATE TEMPORARY TABLE original AS SELECT * FROM tracking_records;
SQL
  for direction in up up down down; do
    cat "sql/tracking_visit_open_${direction}.sql"
    if [[ "$direction" == up ]]; then
      cat <<'SQL'
INSERT INTO assertions SELECT COUNT(*)=6 FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='tracking_records' AND index_name='tracking_visit_open';
INSERT INTO assertions SELECT COUNT(*)=3 AND SUM(tracking_is_open)=1 AND SUM(tracking_record_bytes=CAST(record_id AS BINARY))=3 AND SUM(tracking_is_open=1 AND record_id='a')=1 FROM tracking_records;
SQL
    else
      cat <<'SQL'
INSERT INTO assertions SELECT COUNT(*)=0 FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='tracking_records' AND index_name='tracking_visit_open';
INSERT INTO assertions SELECT COUNT(*)=0 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='tracking_records' AND column_name IN ('tracking_is_open','tracking_record_bytes');
SQL
    fi
    cat <<'SQL'
INSERT INTO assertions SELECT COUNT(*)=3 FROM tracking_records;
INSERT INTO assertions SELECT COUNT(*)=3 FROM original o JOIN tracking_records t USING(tenant_id,kind,record_id)
 WHERE t.owner_id=o.owner_id AND t.visitor_key=o.visitor_key AND t.session_id=o.session_id
 AND t.content_id=o.content_id AND t.share_id=o.share_id AND t.occurred_at=o.occurred_at AND t.payload=o.payload;
SQL
  done
  echo "SELECT COUNT(*) AS checks_passed FROM assertions;"
} | mysql_local "$schema"
