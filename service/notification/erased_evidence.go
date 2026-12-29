package notification

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Legacy workers generated 16 fresh random bytes per claim, encoded as 32
// lowercase hex digits. Only that exact format or its new sent: form can
// authenticate a late reply. Never promote an arbitrary old token to evidence.
const validLeaseSuffix = `(RIGHT(d.lease_token,32) REGEXP '^[0-9a-f]{32}$'
 AND BINARY d.lease_token=BINARY LOWER(d.lease_token))`
const validDispatchLease = `((OCTET_LENGTH(d.lease_token)=32 OR
 (OCTET_LENGTH(d.lease_token)=37 AND BINARY LEFT(d.lease_token,5)='sent:'))
 AND ` + validLeaseSuffix + `)`
const validUnsentLease = `(OCTET_LENGTH(d.lease_token)=39 AND BINARY LEFT(d.lease_token,7)='unsent:'
 AND ` + validLeaseSuffix + `)`

// A pending row or a new worker's intact pre-send fence is safe to cancel
// only when there is no provider evidence. Legacy leases are ambiguous.
const cancelDispatch = `
SET d.status=IF((d.status='pending' OR (` + validUnsentLease + `))
 AND d.provider_msg_id='' AND d.provider_status='' AND d.provider_received_at IS NULL,'cancelled','unknown'),
 d.lease_token=IF(` + validDispatchLease + `,SHA2(d.lease_token,256),NULL),
 d.lease_until=NULL,d.next_attempt_at=NULL,d.updated_at=?`

// Never copy free text, the original message number or recipient identifiers.
// In particular provider failure messages may themselves contain personal data.
const receiptCategory = `CASE WHEN LOWER(r.provider_status)='success' THEN 'success'
 WHEN LOWER(r.provider_status) LIKE 'failed%' THEN 'failed' ELSE 'other' END`

// Called before deleting the delivery, in the same transaction and after the
// event-job lock. A live worker can still attach a late provider number by
// proving possession of the original high-entropy dispatch token.
func (s *SQLStore) preserveErasedDispatches(ctx context.Context, tx *sql.Tx, from string, args []any) error {
	// Select all matching rows FOR UPDATE, even unsent ones. Filtering them
	// out in WHERE would let a concurrent worker cross BeginDelivery before
	// DELETE, after we had already decided which evidence to preserve.
	rows, err := tx.QueryContext(ctx, `SELECT
 CASE WHEN d.status='processing' AND `+validDispatchLease+` THEN SHA2(d.lease_token,256)
 WHEN d.status='unknown' AND OCTET_LENGTH(d.lease_token)=64 AND d.lease_token REGEXP '^[0-9a-f]{64}$' AND BINARY d.lease_token=BINARY LOWER(d.lease_token) THEN d.lease_token
 ELSE SHA2(UUID(),256) END, d.provider_msg_id, IF(d.status='accepted','accepted','unknown'),
 CASE WHEN d.provider_received_at IS NULL THEN '' WHEN LOWER(d.provider_status)='success' THEN 'success'
 WHEN LOWER(d.provider_status) LIKE 'failed%' THEN 'failed' ELSE 'other' END,d.provider_received_at,d.created_at,
 (d.status IN ('accepted','unknown') OR d.provider_msg_id<>'' OR d.provider_received_at IS NOT NULL OR d.provider_status<>''
 OR (d.status='processing' AND NOT COALESCE(`+validUnsentLease+`,FALSE))) `+from+`
 ORDER BY d.delivery_id FOR UPDATE`, args...)
	if err != nil {
		return storeError("delete_evidence_lock", err)
	}
	defer rows.Close()
	type evidence struct {
		attempt, provider, state, receipt string
		received                          sql.NullTime
		created                           time.Time
	}
	var batch []evidence
	for rows.Next() {
		var e evidence
		var keep bool
		if err := rows.Scan(&e.attempt, &e.provider, &e.state, &e.receipt, &e.received, &e.created, &keep); err != nil {
			return storeError("delete_evidence_scan", err)
		}
		if keep {
			batch = append(batch, e)
		}
	}
	if err := rows.Err(); err != nil {
		return storeError("delete_evidence_rows", err)
	}
	for _, e := range batch {
		_, err = tx.ExecContext(ctx, `INSERT INTO mini_notification_erased_evidence
 (tenant_id,attempt_hash,provider_hash,dispatch_state,receipt_result,receipt_at,created_at)
 VALUES(?,?,SHA2(CONCAT(?,':',NULLIF(?,'')),256),?,?,?,?)`, s.tenant, e.attempt, s.tenant, e.provider, e.state, e.receipt, e.received, e.created)
		if err != nil {
			return storeError("delete_evidence_insert", err)
		}
		if e.provider != "" {
			if err := s.absorbErasedReceipt(ctx, tx, e.provider); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *SQLStore) absorbErasedReceipt(ctx context.Context, tx *sql.Tx, provider string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE mini_notification_erased_evidence e JOIN mini_notification_provider_receipts r
 ON r.tenant_id=e.tenant_id AND r.provider_msg_id=? AND BINARY r.provider_msg_id=?
 SET e.receipt_result=`+receiptCategory+`,e.receipt_at=r.received_at
 WHERE e.tenant_id=? AND e.provider_hash=SHA2(CONCAT(?,':',?),256)
 AND (e.receipt_at IS NULL OR e.receipt_at<r.received_at)`, provider, provider, s.tenant, s.tenant, provider); err != nil {
		return storeError("erase_receipt_copy", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM mini_notification_provider_receipts WHERE tenant_id=? AND provider_msg_id=? AND BINARY provider_msg_id=?`, s.tenant, provider, provider); err != nil {
		return storeError("erase_receipt_clear", err)
	}
	return nil
}

func (s *SQLStore) completeErasedAttempt(ctx context.Context, tx *sql.Tx, token, provider string) error {
	var stored sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT provider_hash FROM mini_notification_erased_evidence
 WHERE tenant_id=? AND attempt_hash=SHA2(?,256) AND (provider_hash IS NULL OR provider_hash=SHA2(CONCAT(?,':',?),256)) FOR UPDATE`,
		s.tenant, token, s.tenant, provider).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return storeError("erased_attempt_lookup", err)
	}
	if !stored.Valid {
		if _, err = tx.ExecContext(ctx, `UPDATE mini_notification_erased_evidence SET provider_hash=SHA2(CONCAT(?,':',?),256)
 WHERE tenant_id=? AND attempt_hash=SHA2(?,256) AND provider_hash IS NULL`, s.tenant, provider, s.tenant, token); err != nil {
			return storeError("erased_attempt_complete", err)
		}
	}
	return s.absorbErasedReceipt(ctx, tx, provider)
}

// The conditional receipt insert excludes erased messages. If erasure races
// the callback, take the evidence lock first and remove any pre-existing raw
// receipt in the same transaction. Never hold a live delivery lock here.
func (s *SQLStore) recordErasedReceipt(ctx context.Context, provider, status string, at time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, storeError("erased_receipt_begin", err)
	}
	defer tx.Rollback()
	var matched bool
	err = tx.QueryRowContext(ctx, `SELECT TRUE FROM mini_notification_erased_evidence
 WHERE tenant_id=? AND provider_hash=SHA2(CONCAT(?,':',?),256) LIMIT 1 FOR UPDATE`, s.tenant, s.tenant, provider).Scan(&matched)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, storeError("erased_receipt_lookup", err)
	}
	if err = s.absorbErasedReceipt(ctx, tx, provider); err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE mini_notification_erased_evidence SET receipt_result=CASE
 WHEN LOWER(?)='success' THEN 'success' WHEN LOWER(?) LIKE 'failed%' THEN 'failed' ELSE 'other' END,receipt_at=?
 WHERE tenant_id=? AND provider_hash=SHA2(CONCAT(?,':',?),256) AND (receipt_at IS NULL OR receipt_at<?)`, status, status, at, s.tenant, s.tenant, provider, at); err != nil {
		return false, storeError("erased_receipt_save", err)
	}
	if err = tx.Commit(); err != nil {
		return false, storeError("erased_receipt_commit", err)
	}
	return matched, nil
}
