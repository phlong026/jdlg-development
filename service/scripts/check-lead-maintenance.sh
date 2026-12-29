#!/usr/bin/env bash
# Run only inside a throwaway MySQL 8 container. No caller-selected database or remote host.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ -f /.dockerenv && "$PWD" == /tmp/leadcheck/service ]] || { echo 'Use the isolated test container (see 线索维护演练).' >&2; exit 1; }
schema="jdlg_lead_qa_$$_$RANDOM"
mysql_local() {
  mysql --no-defaults --protocol=TCP --host=127.0.0.1 --port=3306 --user=root \
    --default-character-set=utf8mb4 --batch --skip-column-names "$@"
}
mysql_local -e "CREATE DATABASE $schema CHARACTER SET utf8mb4"
trap 'mysql_local -e "DROP DATABASE $schema"' EXIT
db() { mysql_local "$schema" "$@"; }
# Exercise the actual table definitions, including defaults, consent versions and indexes.
ddl() {
  local table=$1 file=$2 line active=0
  while IFS= read -r line; do
    if [[ "$line" == "CREATE TABLE IF NOT EXISTS $table (" ]]; then active=1; fi
    if ((active)); then
      if [[ "$line" == ")"* ]]; then echo ') ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;'; return; fi
      printf '%s\n' "$line"
    fi
  done <"$file"
  echo "Missing DDL for $table" >&2
  return 1
}
{
  for table in customer_leads customer_lead_followups customer_service_events business_contact_consents; do
    ddl "$table" model/customer_service.go
  done
  ddl user_identities model/user_identity.go
  ddl tracking_records sql/share_tracking_up.sql
  ddl customer_lead_crm_delivery sql/customer_lead_crm_delivery_up.sql
} | db
phone=sql/backfill_customer_leads_phone.sql
merge=sql/merge_duplicate_customer_leads.sql
# Never edit either SQL file. Approval and the documented undo run only in this generated schema.
emit() {
  local file=$1 mode=$2 line undo=0
  while IFS= read -r line || [[ -n "$line" ]]; do
    if [[ "$mode" == undo ]]; then
      if [[ "$line" == '-- START TRANSACTION;' ]]; then undo=1; fi
      if [[ "$line" == '-- SET @restore_batch_id = NULL;' ]]; then
        printf "SET @restore_batch_id='%s';\n" "$3"
        continue
      fi
      if ((undo)); then
        printf '%s\n' "${line#-- }"
        if [[ "$line" == '-- COMMIT;' ]]; then return; fi
      fi
      continue
    fi
    if [[ "$line" == '-- 二、'* ]]; then
      if [[ "$mode" == preview ]]; then return; fi
      printf '%s\n' "${3:-}"
    fi
    if [[ "$line" == 'ROLLBACK;' && "$mode" == approve ]]; then echo 'COMMIT;'; return; fi
    printf '%s\n' "$line"
  done <"$file"
  [[ "$mode" == dry ]]
}
assert_sql() {
  if [[ $(db -e "SELECT ($2)") != 1 ]]; then echo "FAIL $1" >&2; exit 1; fi
  echo "PASS $1"
}
db <<'SQL'
INSERT INTO customer_leads (id,user_id,phone,phone_source,updated_at)
VALUES (1,1,' ','legacy_unknown','2025-01-01'),(2,2,'manual','user_provided','2025-01-01'),
 (3,3,'','online_only','2025-01-01'),(4,4,'','none','2025-01-01'),(5,5,'','none','2025-01-01'),
 (6,6,'','none','2025-01-01'),(7,7,'','none','2025-01-01'),(8,8,'','none','2025-01-01'),
 (9,9,'','none','2025-01-01'),(10,10,'','none','2025-01-01'),(11,11,'','none','2025-01-01'),
 (12,12,'','none','2025-01-01'),(13,13,'','none','2025-01-01'),(14,14,'','none','2025-01-01'),
 (15,0,'','none','2025-01-01'),(16,16,'','none','2025-01-01'),(17,17,'','none','2025-01-01');
INSERT INTO business_contact_consents(user_id,accepted,revision)
 SELECT user_id,user_id<>6,IF(user_id=10,0,2) FROM customer_leads WHERE user_id<>11;
UPDATE business_contact_consents SET purpose='other' WHERE user_id=8;
UPDATE business_contact_consents SET consent_version='other' WHERE user_id=9;
INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at)
 SELECT user_id,'phone',IF(id=5,'bad',CONCAT('138',LPAD(user_id,8,'0'))),IF(id=7,NULL,NOW()) FROM customer_leads WHERE id<>16;
INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (4,'phone','13900000004',NULL);
INSERT INTO customer_leads(id,user_id,phone,phone_source,phone_consent_revision,status,assigned_to,intent_level,updated_at)
 VALUES (21,21,'','none',0,'new','owner','low','2025-01-01'),
 (22,21,'13900000021','account_bound',2,'contacted','','high','2025-01-02'),
 (23,21,'','none',0,'converted','','low','2025-01-01'),
 (31,31,'','none',0,'new','','low','2025-01-01'),(32,31,'','none',0,'new','','low','2025-01-01'),
 (41,41,'','online_only',0,'new','','low','2025-01-01'),(42,41,'13900000041','user_provided',0,'new','','low','2025-01-01'),
 (51,51,'','none',0,'new','','low','2025-01-01'),(52,51,'13900000051','account_bound',1,'new','','low','2025-01-01'),
 (61,61,'','none',0,'new','','low','2025-01-01'),(62,61,'13900000061','user_provided',0,'new','','low','2025-01-01'),
 (71,71,'13900000051','legacy_unknown',0,'new','','low','2025-01-01'),
 (81,81,'','none',0,'new','A','low','2025-01-01'),(82,81,'','none',0,'new','B','low','2025-01-01');
UPDATE customer_leads SET demand_summary='139-0000-0021',wechat='+86 139 0000 0021',updated_at=updated_at WHERE id=22;
INSERT INTO business_contact_consents(user_id,accepted,revision) VALUES (21,1,2),(51,1,2);
INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at)
 VALUES (21,'phone','13900000021',NOW()),(51,'phone','13900000051',NOW());
INSERT INTO tracking_records(tenant_id,kind,record_id,occurred_at,payload)
 SELECT 'qa','business',id,NOW(),JSON_OBJECT('business_record_id',CONCAT('lead:',id)) FROM customer_leads WHERE id IN(21,31,32);
INSERT INTO customer_lead_followups(id,lead_id) VALUES(1,22);
INSERT INTO customer_lead_followups(id,lead_id,operator_name) VALUES(2,71,'dedup-merge-20261020');
INSERT INTO customer_service_events(id,lead_id) VALUES(1,22);
INSERT INTO customer_lead_crm_delivery(lead_id,customer_id) VALUES(22,'qa-crm');
SQL
preview=$( { emit "$phone" preview; echo "SELECT CONCAT('eligible=',GROUP_CONCAT(lead_id ORDER BY lead_id)) FROM tmp_lead_phone_candidates WHERE lead_id<20;"; } | db)
summary=$( { emit "$merge" preview; echo "SELECT CONCAT('leaked=',COUNT(*)) FROM tmp_dup_agg WHERE merged_remark LIKE '%139%';"; } | db)
fail=0
if [[ "$preview" != *'eligible=1,12,13,14,17' || "$preview" != *'138****0001'* || "$preview" == *'138000000'* ]]; then
  echo 'FAIL backfill eligibility or masking'; fail=1
fi
if [[ "$summary" != *'leaked=0' || "$summary" == *'139000000'* || "$summary" == *'139-0000'* || "$summary" != *'跟进人冲突'* || "$summary" != *'qa-crm'* ]]; then
  echo 'FAIL merge preview or remark privacy'; fail=1
fi
((fail==0)) || exit 1
echo 'PASS previews, consent eligibility, masked output, CRM warning'
emit "$phone" dry | db >/dev/null
assert_sql 'backfill dry run rollback' "(SELECT COUNT(*) FROM customer_leads_phone_backfill_bak_v2)=0 AND (SELECT phone_source FROM customer_leads WHERE id=1)='legacy_unknown'"
emit "$phone" approve "UPDATE business_contact_consents SET accepted=0,revision=3 WHERE user_id=12;
UPDATE customer_leads SET phone='manual',phone_source='user_provided' WHERE id=13;
INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES(14,'phone','13900000014',NOW());" | db >/dev/null
assert_sql 'backfill accepted grant and clock' "(SELECT phone='13800000001' AND phone_source='account_bound' AND phone_consent_revision=2 AND updated_at='2025-01-01' FROM customer_leads WHERE id=1)"
assert_sql 'backfill rechecks withdrawal, manual edits and multiple identities' "(SELECT COUNT(*) FROM customer_leads WHERE id IN(12,14) AND phone='')=2 AND (SELECT phone FROM customer_leads WHERE id=13)='manual' AND NOT EXISTS(SELECT 1 FROM customer_leads_phone_backfill_bak_v2 WHERE lead_id IN(12,13,14))"
emit "$phone" approve | db >/dev/null
db -e "UPDATE customer_leads SET phone_source='user_provided',phone_consent_revision=0 WHERE id=17"
phone_batch=$(db -e 'SELECT batch_id FROM customer_leads_phone_backfill_bak_v2 WHERE lead_id=1')
emit "$phone" undo 'not-approved' | db >/dev/null
assert_sql 'backfill refuses unknown batch' "(SELECT phone_source FROM customer_leads WHERE id=1)='account_bound'"
emit "$phone" undo "$phone_batch" | db >/dev/null
assert_sql 'backfill repeat and undo preserve manual provenance' "(SELECT phone_source='legacy_unknown' AND LENGTH(phone)=1 AND phone_consent_revision=0 FROM customer_leads WHERE id=1) AND (SELECT phone_source='user_provided' AND phone='13800000017' FROM customer_leads WHERE id=17)"
emit "$merge" dry | db >/dev/null
assert_sql 'merge dry run rollback' "(SELECT COUNT(*) FROM customer_leads_merge_bak_v2)=0 AND (SELECT lead_id FROM customer_lead_followups WHERE id=1)=22"
db -e "CREATE TRIGGER qa_move_fault BEFORE UPDATE ON customer_service_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='qa_move_fault'"
if result=$(emit "$merge" approve | db 2>&1); then echo 'FAIL injected fault did not stop merge'; exit 1; fi
[[ "$result" == *qa_move_fault* ]] || { echo 'FAIL unexpected merge error'; exit 1; }
db -e 'DROP TRIGGER qa_move_fault'
assert_sql 'merge fault rolls back movement and all journals' "(SELECT lead_id FROM customer_lead_followups WHERE id=1)=22 AND (SELECT COUNT(*) FROM customer_leads_merge_bak_v2)=0 AND (SELECT COUNT(*) FROM customer_leads_merge_map_v2)=0 AND (SELECT COUNT(*) FROM customer_leads_merge_moves_v2)=0"
emit "$merge" approve "UPDATE business_contact_consents SET accepted=0,revision=3 WHERE user_id=21;
UPDATE customer_leads SET name='manual',updated_at=updated_at WHERE id=62;" | db >/dev/null
assert_sql 'merge skips withdrawn grant and manual edit after preview' "(SELECT COUNT(*) FROM customer_leads WHERE id IN (22,62) AND status<>'invalid')=2 AND NOT EXISTS(SELECT 1 FROM customer_leads_merge_map_v2 WHERE user_id IN (21,61))"
assert_sql 'online preference and obsolete grant never copied' "(SELECT COUNT(*) FROM customer_leads WHERE id IN(41,51) AND phone='' AND remark NOT LIKE '%139000000%')=2 AND (SELECT phone_source FROM customer_leads WHERE id=41)='online_only'"
db -e "UPDATE business_contact_consents SET accepted=1,revision=4 WHERE user_id=21;
UPDATE customer_leads SET phone_consent_revision=4,updated_at=updated_at WHERE id=22"
emit "$merge" approve | db >/dev/null
emit "$merge" approve | db >/dev/null
assert_sql 'merge preserves attribution, authorized provenance, intent, time and manual edits' "(SELECT phone='13900000021' AND phone_source='account_bound' AND phone_consent_revision=4 AND assigned_to='owner' AND status='contacted' AND intent_level='high' AND updated_at='2025-01-02' AND remark NOT LIKE '%139000000%' FROM customer_leads WHERE id=21) AND (SELECT phone='13900000061' AND phone_source='user_provided' AND name='manual' FROM customer_leads WHERE id=61)"
assert_sql 'merge journals once, skips conflicting attribution and leaves converted lead' "(SELECT COUNT(*) FROM customer_lead_followups WHERE operator_name='dedup-merge-20261020' AND id<>2)=4 AND (SELECT COUNT(*) FROM customer_leads_merge_map_v2)=4 AND (SELECT COUNT(*) FROM customer_leads_merge_bak_v2)=8 AND (SELECT COUNT(*) FROM customer_leads WHERE id IN(31,32) AND status='new')=2 AND (SELECT COUNT(*) FROM customer_leads WHERE id IN(81,82) AND status='new' AND assigned_to IN ('A','B'))=2 AND (SELECT status FROM customer_leads WHERE id=23)='converted' AND (SELECT status FROM customer_leads WHERE id=22)='invalid'"
assert_sql 'merge moves followups and events' "(SELECT lead_id FROM customer_lead_followups WHERE id=1)=21 AND (SELECT lead_id FROM customer_service_events WHERE id=1)=21"
batch_one=$(db -e 'SELECT batch_id FROM customer_leads_merge_map_v2 WHERE user_id=41')
batch_two=$(db -e 'SELECT batch_id FROM customer_leads_merge_map_v2 WHERE user_id=21')
[[ -n "$batch_one" && -n "$batch_two" && "$batch_one" != "$batch_two" ]]
db -e "UPDATE customer_leads SET name='review',updated_at=updated_at WHERE id=21"
emit "$merge" undo "$batch_two" | db >/dev/null
assert_sql 'undo blocks entire batch after manual edits' "(SELECT name FROM customer_leads WHERE id=21)='review' AND (SELECT status FROM customer_leads WHERE id=62)='invalid' AND (SELECT lead_id FROM customer_lead_followups WHERE id=1)=21"
db -e "UPDATE customer_leads SET name='',updated_at=updated_at WHERE id=21"
emit "$merge" undo "$batch_two" | db >/dev/null
assert_sql 'undo limited to approved batch and exact audit IDs' "(SELECT status FROM customer_leads WHERE id=62)='new' AND (SELECT status FROM customer_leads WHERE id=42)='invalid' AND (SELECT COUNT(*) FROM customer_lead_followups)=4 AND (SELECT lead_id FROM customer_lead_followups WHERE id=2)=71"
db -e "UPDATE customer_leads SET name='after undo',updated_at=updated_at WHERE id=21"
emit "$merge" undo "$batch_two" | db >/dev/null
assert_sql 'repeat undo never overwrites later work' "(SELECT name FROM customer_leads WHERE id=21)='after undo'"
emit "$merge" undo "$batch_one" | db >/dev/null
assert_sql 'undo restores records and original followup and event' "(SELECT lead_id FROM customer_lead_followups WHERE id=1)=22 AND (SELECT lead_id FROM customer_service_events WHERE id=1)=22 AND (SELECT COUNT(*) FROM customer_lead_followups)=2 AND (SELECT status='new' AND phone='' AND phone_source='none' AND updated_at='2025-01-01' FROM customer_leads WHERE id=21) AND (SELECT status FROM customer_leads WHERE id=22)='contacted'"
