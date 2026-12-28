package route

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"

	"service/contentimport"
	"service/tracking"
)

// ImportReconciliation is a single, independently reviewed case. References
// to the external case file and settlement are digests, never raw invoices.
// Pointers distinguish an explicitly verified zero from missing evidence.
type ImportReconciliation struct {
	Action          string                 `json:"action"`
	Batch           string                 `json:"batch"`
	Tenant          string                 `json:"tenant_id"`
	ID              string                 `json:"import_id"`
	Actor           int64                  `json:"actor_id"`
	Owner           string                 `json:"owner_id"`
	Key             string                 `json:"idempotency_key"`
	Platform        contentimport.Platform `json:"platform"`
	ContentID       string                 `json:"content_id"`
	ContentStatus   string                 `json:"content_status"`
	Revision        int                    `json:"revision"`
	Version         *int                   `json:"version"`
	Hidden          *bool                  `json:"hidden"`
	Operator        int64                  `json:"operator_id"`
	Reviewer        int64                  `json:"reviewer_id"`
	EvidenceSHA256  string                 `json:"evidence_sha256"`
	StatementSHA256 string                 `json:"statement_sha256"`
	FeeResult       string                 `json:"fee_result"`
	Provider        string                 `json:"provider"`
	SettlementRef   string                 `json:"settlement_ref"`
	ChargeMinor     *int64                 `json:"charge_minor"`
	RefundMinor     *int64                 `json:"refund_minor"`
	NetMinor        *int64                 `json:"net_minor"`
	Currency        string                 `json:"currency"`
}

type ImportReconciliationResult struct {
	From           string `json:"from"`
	To             string `json:"to"`
	Digest         string `json:"approval_sha256"`
	Applied        bool   `json:"applied"`
	AlreadyApplied bool   `json:"already_applied"`
}

var (
	errReview    = errors.New("historical import evidence incomplete or changed")
	oldImportID  = regexp.MustCompile(`^[-_][a-zA-Z0-9_-]{31}$`)
	reviewBatch  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
	currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)
)

func reviewDigest(value string) bool {
	b, err := hex.DecodeString(value)
	return err == nil && len(b) == sha256.Size && value == hex.EncodeToString(b) && [32]byte(b) != [32]byte{}
}

func (r ImportReconciliation) valid() bool {
	if (r.Action != "close" && r.Action != "reverse") || !reviewBatch.MatchString(r.Batch) ||
		r.Actor <= 0 || r.Operator <= 0 || r.Reviewer <= 0 || r.Operator == r.Reviewer ||
		!oldImportID.MatchString(r.ContentID) || r.Revision < 1 || r.Version == nil || *r.Version < 0 || r.Hidden == nil ||
		!reviewDigest(r.EvidenceSHA256) || !reviewDigest(r.StatementSHA256) || !reviewDigest(r.SettlementRef) ||
		!currencyCode.MatchString(r.Currency) || r.ChargeMinor == nil || r.RefundMinor == nil || r.NetMinor == nil ||
		*r.ChargeMinor < 0 || *r.RefundMinor < 0 || *r.RefundMinor > *r.ChargeMinor || *r.NetMinor != *r.ChargeMinor-*r.RefundMinor {
		return false
	}
	switch r.Platform {
	case contentimport.Douyin, contentimport.Xiaohongshu:
		if r.Provider != "douyidou" {
			return false
		}
	case contentimport.Channels:
		if r.Provider != "yuanbao" {
			return false
		}
	default:
		return false
	}
	return (r.FeeResult == "settled" && *r.ChargeMinor > 0) || (r.FeeResult == "confirmed_free" && *r.ChargeMinor == 0)
}

// ReconcileHistoricalImport is an offline operation, never an HTTP route.
// A dry run opens a consistent, read-only snapshot. Apply locks the job first
// and repeats every check (including ACL and reverse lookups) under SERIALIZABLE.
func ReconcileHistoricalImport(ctx context.Context, db *sql.DB, r ImportReconciliation, expected string) (ImportReconciliationResult, error) {
	var empty ImportReconciliationResult
	apply := expected != ""
	if !r.valid() || apply && !reviewDigest(expected) {
		return empty, errReview
	}
	jobs, err := contentimport.NewSQLStore(db, r.Tenant)
	if err != nil {
		return empty, errReview
	}
	opts := sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	if apply {
		opts = sql.TxOptions{Isolation: sql.LevelSerializable}
	}
	tx, err := db.BeginTx(ctx, &opts)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	job, hidden, docHash, err := jobs.ReviewJob(ctx, tx, r.ID, apply)
	if err != nil {
		return empty, err
	}
	if job.Actor != r.Actor || job.Owner != r.Owner || job.Key != r.Key || job.Platform != r.Platform || hidden != *r.Hidden {
		return empty, errReview
	}
	ctx = tracking.WithSourceTransaction(ctx, tx)
	scope, err := loadMiniTrackingMaterialScope(ctx, db, r.Tenant, r.Actor)
	if err != nil || !scope.Manage || !scope.Allows(r.Owner) {
		return empty, errReview
	}
	// The external approval process authenticates the people and retains the
	// statement. Also re-check both active grants here and bind their versions
	// so an approval cannot survive revocation and re-grant.
	var grants [2]int64
	for i, id := range []int64{r.Operator, r.Reviewer} {
		access, err := readActiveTrackingManagementAccess(ctx, db, id)
		if err != nil || !access.Enabled || access.Scope != "platform_admin" || access.Version <= 0 {
			return empty, errReview
		}
		grants[i] = access.Version
	}
	snapshot, err := r.verifyHistory(ctx, tx, job, scope, docHash)
	if err != nil {
		return empty, err
	}
	result, original, err := r.transition(ctx, tx, job, snapshot, grants)
	if err != nil {
		return empty, err
	}
	if !apply {
		return result, nil
	}
	if expected != result.Digest {
		return empty, errReview
	}
	if result.AlreadyApplied {
		return result, nil
	}
	if err := r.record(ctx, tx, job, original, snapshot, result); err != nil {
		return empty, err
	}
	if err := tx.Commit(); err != nil {
		return empty, err
	}
	result.Applied = true
	return result, nil
}

func (r ImportReconciliation) transition(ctx context.Context, tx *sql.Tx, j contentimport.Job, snapshot string, grants [2]int64) (ImportReconciliationResult, string, error) {
	var result ImportReconciliationResult
	original, held, closed := contentimport.Downloading, contentimport.Review, contentimport.Reconciled
	if r.ContentStatus == "deleted" {
		closed = contentimport.Removed
	}
	switch {
	case j.ErrorCode == "invalid_draft" && closed == contentimport.Removed && j.LeaseToken == "" && j.LeaseUntil.IsZero():
		original, held = contentimport.Failed, contentimport.Failed
	case j.ErrorCode == "" && j.LeaseToken != "" && !j.LeaseUntil.IsZero():
	default:
		return result, "", errReview
	}
	result.From, result.To = held, closed
	if r.Action == "reverse" {
		result.From, result.To = closed, held
	}
	result.Digest = reviewHash("import-review-v1", r, snapshot, result.From, result.To, grants)
	// Reversals are additional journal entries. No action erases or overwrites
	// the first decision, and reversing never restores a claimable status.
	rows, err := tx.QueryContext(ctx, `SELECT action,snapshot_sha256,approval_sha256 FROM content_import_reconciliations WHERE tenant_id=? AND import_id=?`, r.Tenant, r.ID)
	if err != nil {
		return result, "", err
	}
	defer rows.Close()
	prior := map[string]string{}
	for rows.Next() {
		var kind, hash, digest string
		if err := rows.Scan(&kind, &hash, &digest); err != nil {
			return result, "", err
		}
		if hash != snapshot || !reviewDigest(digest) || prior[kind] != "" || (kind != "close" && kind != "reverse") {
			return result, "", errReview
		}
		prior[kind] = digest
	}
	if err := rows.Err(); err != nil {
		return result, "", err
	}
	if (r.Action == "close" && prior["reverse"] != "") || (r.Action == "reverse" && prior["close"] == "") {
		return result, "", errReview
	}
	if prev := prior[r.Action]; prev != "" {
		if prev != result.Digest || j.Status != result.To {
			return result, "", errReview
		}
		result.AlreadyApplied = true
	} else if j.Status != result.From {
		return result, "", errReview
	}
	return result, original, nil
}

func (r ImportReconciliation) record(ctx context.Context, tx *sql.Tx, j contentimport.Job, original, snapshot string, result ImportReconciliationResult) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO content_import_reconciliations
  (tenant_id,import_id,action,batch_id,actor_id,owner_id,content_id,content_status,revision,version,history_hidden,
  original_status,from_status,to_status,original_error,operator_id,reviewer_id,provider,settlement_ref,fee_result,
  currency,charge_minor,refund_minor,net_minor,statement_sha256,evidence_sha256,snapshot_sha256,approval_sha256,recorded_at_utc)
  VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,UTC_TIMESTAMP(6))`,
		r.Tenant, r.ID, r.Action, r.Batch, r.Actor, r.Owner, r.ContentID, r.ContentStatus, r.Revision, *r.Version, *r.Hidden,
		original, result.From, result.To, j.ErrorCode, r.Operator, r.Reviewer, r.Provider, r.SettlementRef, r.FeeResult,
		r.Currency, *r.ChargeMinor, *r.RefundMinor, *r.NetMinor, r.StatementSHA256, r.EvidenceSHA256, snapshot, result.Digest)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE content_import_jobs SET status=? WHERE tenant_id=? AND import_id=? AND status=? AND actor_id=? AND owner_id=? AND content_id='' AND error_code=?`, result.To, r.Tenant, r.ID, result.From, r.Actor, r.Owner, j.ErrorCode)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errReview
	}
	return nil
}

func reviewHash(parts ...any) string {
	data, err := json.Marshal(parts)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
