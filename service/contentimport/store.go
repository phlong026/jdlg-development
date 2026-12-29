package contentimport

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"service/tracking"
)

const (
	maxResolutionBytes = 2 << 20
	maxPendingPerActor = 20
)

var (
	storeIDPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_:-]{0,127}$`)
	errorCodePattern  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	targetAppPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{0,64}$`)
	errInvalidRequest = errors.New("content import: invalid request")
)

type SQLStore struct {
	db     *sql.DB
	tenant string
	now    func() time.Time
	random func() (string, error)
}

var _ JobStore = (*SQLStore)(nil)

func NewSQLStore(db *sql.DB, tenant string) (*SQLStore, error) {
	if db == nil || !storeIDPattern.MatchString(tenant) || len(tenant) > 64 {
		return nil, errInvalidRequest
	}
	return &SQLStore{db: db, tenant: tenant, now: func() time.Time { return time.Now().UTC() }, random: secureStoreToken}, nil
}

func (s *SQLStore) VerifySchema(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, jobSelect+` LIMIT 0`)
	if err != nil {
		return importStoreError("verify_schema", err)
	}
	if err := rows.Close(); err != nil {
		return importStoreError("verify_schema_close", err)
	}
	return nil
}

func (s *SQLStore) Submit(ctx context.Context, request Request) (Job, error) {
	request, semanticHash, err := s.validateRequest(request)
	if err != nil {
		return Job{}, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return Job{}, importStoreError("submit_begin", err)
	}
	defer tx.Rollback()

	existing, err := queryJob(ctx, tx, jobSelect+` WHERE tenant_id=? AND actor_id=? AND idempotency_key=? FOR UPDATE`, s.tenant, request.Actor, request.Key)
	if err == nil {
		if existing.historyHidden || existing.semanticsHash != semanticHash {
			return Job{}, ErrConflict
		}
		if err := tx.Commit(); err != nil {
			return s.readCommittedSubmission(ctx, request, semanticHash, err)
		}
		return publicJob(existing.Job), nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Job{}, importStoreError("submit_existing", err)
	}

	var pending int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM content_import_jobs WHERE tenant_id=? AND actor_id=? AND status IN ('queued','resolving','downloading') FOR UPDATE`, s.tenant, request.Actor).Scan(&pending); err != nil {
		return Job{}, importStoreError("submit_pending_count", err)
	}
	if pending >= maxPendingPerActor {
		return Job{}, ErrConflict
	}
	id, err := s.random()
	if err != nil {
		return Job{}, importStoreError("submit_id", err)
	}
	now := s.now().UTC()
	job := Job{ID: id, Tenant: s.tenant, Actor: request.Actor, Owner: request.Owner, URL: request.URL, Platform: request.Platform, Rights: request.Rights, Key: request.Key, TargetMPAppID: request.TargetMPAppID, Status: Queued, CreatedAt: now, UpdatedAt: now}
	_, err = tx.ExecContext(ctx, `INSERT INTO content_import_jobs (tenant_id,import_id,actor_id,owner_id,idempotency_key,semantics_hash,source_url,platform,rights,target_mp_appid,status,content_id,error_code,request_sent,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,'queued','','',FALSE,?,?)`, s.tenant, job.ID, job.Actor, job.Owner, job.Key, semanticHash, job.URL, job.Platform, job.Rights, job.TargetMPAppID, now, now)
	if err != nil {
		// A concurrent insert may have won the unique idempotency key. Resolve it
		// inside this transaction rather than interpreting driver-specific errors.
		existing, lookupErr := queryJob(ctx, tx, jobSelect+` WHERE tenant_id=? AND actor_id=? AND idempotency_key=?`, s.tenant, request.Actor, request.Key)
		if lookupErr == nil {
			if existing.historyHidden || existing.semanticsHash != semanticHash {
				return Job{}, ErrConflict
			}
			if commitErr := tx.Commit(); commitErr != nil {
				return s.readCommittedSubmission(ctx, request, semanticHash, commitErr)
			}
			return publicJob(existing.Job), nil
		}
		return Job{}, importStoreError("submit_insert", err)
	}
	if err := tx.Commit(); err != nil {
		return s.readCommittedSubmission(ctx, request, semanticHash, err)
	}
	return publicJob(job), nil
}

// A lost COMMIT acknowledgement must not turn a durable import into another
// paid submission. Reuse exactly the actor, key and semantic checks from Submit.
func (s *SQLStore) readCommittedSubmission(ctx context.Context, request Request, semanticHash string, commitErr error) (Job, error) {
	check, cancel := context.WithTimeout(context.WithoutCancel(ctx), workerFinishTimeout)
	defer cancel()
	row, err := queryJob(check, s.db, jobSelect+` WHERE tenant_id=? AND actor_id=? AND idempotency_key=?`, s.tenant, request.Actor, request.Key)
	if err != nil {
		return Job{}, importStoreError("submit_commit", commitErr)
	}
	if row.historyHidden || row.semanticsHash != semanticHash {
		return Job{}, ErrConflict
	}
	return publicJob(row.Job), nil
}

func (s *SQLStore) Get(ctx context.Context, actor int64, id string) (Job, error) {
	if actor <= 0 || !storeIDPattern.MatchString(id) {
		return Job{}, errInvalidRequest
	}
	row, err := queryJob(ctx, s.db, metadataJobSelect+` WHERE tenant_id=? AND actor_id=? AND import_id=? AND history_hidden_at IS NULL`, s.tenant, actor, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, importStoreError("get", err)
	}
	return publicJob(row.Job), nil
}

func (s *SQLStore) List(ctx context.Context, actor int64, owners []string, limit int) ([]Job, error) {
	if actor <= 0 || limit < 1 || limit > 50 {
		return nil, errInvalidRequest
	}
	predicate, ownerArgs, err := importOwnerFilter(owners)
	if err != nil {
		return nil, err
	}
	args := append([]any{s.tenant, actor}, ownerArgs...)
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, metadataJobSelect+` WHERE tenant_id=? AND actor_id=? AND `+predicate+` AND history_hidden_at IS NULL ORDER BY created_at DESC,import_id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, importStoreError("list", err)
	}
	defer rows.Close()
	jobs := make([]Job, 0, limit)
	for rows.Next() {
		row, scanErr := scanJob(rows)
		if scanErr != nil {
			return nil, importStoreError("list_scan", scanErr)
		}
		jobs = append(jobs, publicJob(row.Job))
	}
	if err := rows.Err(); err != nil {
		return nil, importStoreError("list_rows", err)
	}
	return jobs, nil
}

// DeleteHistory marks the entry as hidden while leaving the worker's queue,
// billing evidence and idempotency key in place.
func (s *SQLStore) DeleteHistory(ctx context.Context, actor int64, owners []string, id string) error {
	if actor <= 0 || len(owners) == 0 || !storeIDPattern.MatchString(id) {
		return ErrNotFound
	}
	ownerPredicate, ownerArgs, err := importOwnerFilter(owners)
	if err != nil {
		return err
	}
	predicate := ` WHERE tenant_id=? AND actor_id=? AND import_id=? AND ` + ownerPredicate
	args := append([]any{s.tenant, actor, id}, ownerArgs...)
	updateArgs := append([]any{s.now().UTC()}, args...)
	result, err := s.db.ExecContext(ctx, `UPDATE content_import_jobs SET history_hidden_at=?`+predicate+` AND history_hidden_at IS NULL`, updateArgs...)
	if err != nil {
		return importStoreError("delete_history", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return importStoreError("delete_history_affected", err)
	}
	if affected == 1 {
		return nil
	}
	var present int
	err = s.db.QueryRowContext(ctx, `SELECT 1 FROM content_import_jobs`+predicate, args...).Scan(&present)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return importStoreError("delete_history_verify", err)
	}
	return nil
}

func importOwnerFilter(owners []string) (string, []any, error) {
	if len(owners) == 0 || len(owners) > 100 {
		return "", nil, errInvalidRequest
	}
	ownerSet := make(map[string]struct{}, len(owners))
	for _, owner := range owners {
		if !storeIDPattern.MatchString(owner) {
			return "", nil, errInvalidRequest
		}
		ownerSet[owner] = struct{}{}
	}
	ordered := make([]string, 0, len(ownerSet))
	for owner := range ownerSet {
		ordered = append(ordered, owner)
	}
	sort.Strings(ordered)
	args := make([]any, 0, len(ordered))
	for _, owner := range ordered {
		args = append(args, owner)
	}
	return "owner_id IN (" + strings.Repeat("?,", len(args)-1) + "?)", args, nil
}

func (s *SQLStore) Claim(ctx context.Context, now time.Time, lease time.Duration) (Job, error) {
	if now.IsZero() || lease < time.Second || lease > 10*time.Minute {
		return Job{}, errInvalidRequest
	}
	// Commit each quarantine independently. A later bad snapshot cannot undo
	// earlier holds, and the same poll can still pick up a healthy job.
	for {
		job, err := s.claimNext(ctx, now.UTC(), lease)
		if err != nil || job.Status != Review {
			return job, err
		}
	}
}

func (s *SQLStore) claimNext(ctx context.Context, now time.Time, lease time.Duration) (Job, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return Job{}, importStoreError("claim_begin", err)
	}
	defer tx.Rollback()
	// The provider may have accepted a paid request before the lease expired.
	// Preserve that uncertainty instead of blindly charging and resolving again.
	if _, err := tx.ExecContext(ctx, `UPDATE content_import_jobs SET status='uncertain',error_code='provider_result_unknown',lease_token=NULL,lease_until=NULL,updated_at=? WHERE tenant_id=? AND status='resolving' AND request_sent=TRUE AND resolution_json IS NULL AND lease_until<=?`, now, s.tenant, now); err != nil {
		return Job{}, importStoreError("claim_expire_resolve", err)
	}
	row, payload, err := scanStoredJob(tx.QueryRowContext(ctx, jobSelect+` WHERE tenant_id=? AND (status='queued' OR (status='resolving' AND request_sent=FALSE AND lease_until<=?) OR (status='downloading' AND resolution_json IS NOT NULL AND (lease_until IS NULL OR lease_until<=?))) ORDER BY created_at,import_id LIMIT 1 FOR UPDATE`, s.tenant, now, now))
	if errors.Is(err, sql.ErrNoRows) {
		if commitErr := tx.Commit(); commitErr != nil {
			return Job{}, importStoreError("claim_empty_commit", commitErr)
		}
		return Job{}, ErrNoJob
	}
	if err != nil {
		return Job{}, importStoreError("claim_select", err)
	}
	if row.Status == Downloading {
		hold, err := needsReceiptReview(ctx, tx, row.Job)
		if err != nil {
			return Job{}, importStoreError("claim_receipt", err)
		}
		if hold {
			// The expired lease, original timestamp, idempotency key and snapshot
			// remain intact. Only manual reconciliation may leave this state.
			result, err := tx.ExecContext(ctx, `UPDATE content_import_jobs SET status='review'
				WHERE tenant_id=? AND import_id=? AND status='downloading' AND (lease_until IS NULL OR lease_until<=?)`, s.tenant, row.ID, now)
			if err := checkedImportUpdate("claim_hold", result, err); err != nil {
				return Job{}, err
			}
			if err := tx.Commit(); err != nil {
				return Job{}, importStoreError("claim_hold_commit", err)
			}
			return Job{Status: Review}, nil
		}
	}
	if err := row.decodeSnapshot(payload); err != nil {
		return Job{}, importStoreError("claim_snapshot", err)
	}
	token, err := s.random()
	if err != nil {
		return Job{}, importStoreError("claim_token", err)
	}
	status := row.Status
	if status != Downloading {
		status = Resolving
	}
	until := now.Add(lease)
	result, err := tx.ExecContext(ctx, `UPDATE content_import_jobs SET status=?,lease_token=?,lease_until=?,updated_at=? WHERE tenant_id=? AND import_id=? AND (status='queued' OR (status='resolving' AND request_sent=FALSE AND lease_until<=?) OR (status='downloading' AND resolution_json IS NOT NULL AND (lease_until IS NULL OR lease_until<=?)))`, status, token, until, now, s.tenant, row.ID, now, now)
	if err = checkedImportUpdate("claim_update", result, err); err != nil {
		return Job{}, err
	}
	if err := tx.Commit(); err != nil {
		return Job{}, importStoreError("claim_commit", err)
	}
	row.Status, row.LeaseToken, row.LeaseUntil, row.UpdatedAt = status, token, until, now
	return row.Job, nil
}

// A crash between SaveImportedDraft and Finish can leave a durable receipt.
// Valid IDs resume through the normal authorization and signature checks.
// Never redownload media to replay a receipt that cannot satisfy ready.
func needsReceiptReview(ctx context.Context, tx *sql.Tx, job Job) (bool, error) {
	key := tracking.ImportedDraftResultKey(job.Actor, job.ID)
	var tenant, recordID, owner, contentID string
	var payload []byte
	err := tx.QueryRowContext(ctx, `SELECT tenant_id,record_id,owner_id,content_id,payload FROM tracking_records
		WHERE tenant_id=? AND kind='content_import_result' AND record_id=? FOR UPDATE`, job.Tenant, key).
		Scan(&tenant, &recordID, &owner, &contentID, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var receipt struct {
		ContentID string `json:"content_id"`
		Signature string `json:"signature"`
	}
	if tenant != job.Tenant || recordID != key || owner != job.Owner || !validTerminal(Ready, contentID, "") ||
		json.Unmarshal(payload, &receipt) != nil || receipt.ContentID != contentID || len(receipt.Signature) != sha256.Size*2 {
		return true, nil
	}
	_, err = hex.DecodeString(receipt.Signature)
	return err != nil, nil
}

func (s *SQLStore) BeginResolve(ctx context.Context, id, leaseToken string) error {
	if !storeIDPattern.MatchString(id) || !storeIDPattern.MatchString(leaseToken) {
		return errInvalidRequest
	}
	now := s.now().UTC()
	result, err := s.db.ExecContext(ctx, `UPDATE content_import_jobs SET request_sent=TRUE,updated_at=? WHERE tenant_id=? AND import_id=? AND status='resolving' AND request_sent=FALSE AND lease_token=? AND lease_until>?`, now, s.tenant, id, leaseToken, now)
	return checkedImportUpdate("begin_resolve", result, err)
}

func (s *SQLStore) SaveResolution(ctx context.Context, id, leaseToken string, document Document) error {
	if !storeIDPattern.MatchString(id) || !storeIDPattern.MatchString(leaseToken) {
		return errInvalidRequest
	}
	payload, err := json.Marshal(document)
	if err != nil || len(payload) == 0 || len(payload) > maxResolutionBytes {
		return errInvalidRequest
	}
	now := s.now().UTC()
	result, err := s.db.ExecContext(ctx, `UPDATE content_import_jobs SET status='downloading',resolution_json=?,error_code='',updated_at=? WHERE tenant_id=? AND import_id=? AND status='resolving' AND request_sent=TRUE AND lease_token=? AND lease_until>?`, payload, now, s.tenant, id, leaseToken, now)
	if err != nil && s.confirmResult(ctx, id, `status='downloading' AND request_sent=TRUE
 AND BINARY lease_token=? AND lease_until>? AND resolution_json=?`, leaseToken, s.now().UTC(), payload) {
		return nil
	}
	return checkedImportUpdate("save_resolution", result, err)
}

func (s *SQLStore) Renew(ctx context.Context, id, leaseToken string, now time.Time, extension time.Duration) error {
	if !storeIDPattern.MatchString(id) || !storeIDPattern.MatchString(leaseToken) || now.IsZero() || extension < time.Second || extension > 10*time.Minute {
		return errInvalidRequest
	}
	now = now.UTC()
	result, err := s.db.ExecContext(ctx, `UPDATE content_import_jobs SET lease_until=?,updated_at=? WHERE tenant_id=? AND import_id=? AND status IN ('resolving','downloading') AND lease_token=? AND lease_until>?`, now.Add(extension), now, s.tenant, id, leaseToken, now)
	return checkedImportUpdate("renew", result, err)
}

func (s *SQLStore) Finish(ctx context.Context, id, leaseToken, status, contentID, errorCode string) error {
	if !storeIDPattern.MatchString(id) || !storeIDPattern.MatchString(leaseToken) || !validTerminal(status, contentID, errorCode) {
		return errInvalidRequest
	}
	now := s.now().UTC()
	result, err := s.db.ExecContext(ctx, `UPDATE content_import_jobs SET status=?,content_id=?,error_code=?,resolution_json=CASE WHEN ?='ready' THEN NULL ELSE resolution_json END,lease_token=NULL,lease_until=NULL,updated_at=? WHERE tenant_id=? AND import_id=? AND status IN ('resolving','downloading') AND lease_token=? AND lease_until>?`, status, contentID, errorCode, status, now, s.tenant, id, leaseToken, now)
	if err != nil && s.confirmResult(ctx, id, `status=? AND BINARY content_id=? AND BINARY error_code=?
 AND lease_token IS NULL AND lease_until IS NULL`, status, contentID, errorCode) {
		return nil
	}
	return checkedImportUpdate("finish", result, err)
}

// Read back only after a storage error, never after a lease conflict. The
// caller supplies a fixed predicate for the exact result it attempted to save.
func (s *SQLStore) confirmResult(ctx context.Context, id, predicate string, args ...any) bool {
	check, cancel := context.WithTimeout(context.WithoutCancel(ctx), workerFinishTimeout)
	defer cancel()
	var ok bool
	err := s.db.QueryRowContext(check, `SELECT EXISTS(SELECT 1 FROM content_import_jobs
 WHERE tenant_id=? AND import_id=? AND `+predicate+`)`, append([]any{s.tenant, id}, args...)...).Scan(&ok)
	return err == nil && ok
}

// Retry is intentionally actor-scoped. Uncertain paid requests require manual
// reconciliation and can never be moved back to the automatic resolver queue.
func (s *SQLStore) Retry(ctx context.Context, actor int64, id string) (Job, error) {
	if actor <= 0 || !storeIDPattern.MatchString(id) {
		return Job{}, errInvalidRequest
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return Job{}, importStoreError("retry_begin", err)
	}
	defer tx.Rollback()
	row, err := queryJob(ctx, tx, jobSelect+` WHERE tenant_id=? AND actor_id=? AND import_id=? AND history_hidden_at IS NULL FOR UPDATE`, s.tenant, actor, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, importStoreError("retry_select", err)
	}
	if !canRetryJob(row.Job) {
		return Job{}, ErrConflict
	}
	nextStatus := Downloading
	requestSent := true
	refreshResolution := row.Document != nil && row.ErrorCode == "media_source_expired"
	if row.Document == nil || refreshResolution {
		if row.RequestSent && !retryableConfigurationError(row.ErrorCode) {
			if !refreshResolution {
				return Job{}, ErrConflict
			}
		}
		nextStatus, requestSent = Queued, false
	}
	var pending int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM content_import_jobs WHERE tenant_id=? AND actor_id=? AND status IN ('queued','resolving','downloading') FOR UPDATE`, s.tenant, actor).Scan(&pending); err != nil {
		return Job{}, importStoreError("retry_pending_count", err)
	}
	if pending >= maxPendingPerActor {
		return Job{}, ErrConflict
	}
	now := s.now().UTC()
	result, err := tx.ExecContext(ctx, `UPDATE content_import_jobs SET status=?,request_sent=?,content_id='',error_code='',resolution_json=CASE WHEN ? THEN NULL ELSE resolution_json END,lease_token=NULL,lease_until=NULL,updated_at=? WHERE tenant_id=? AND actor_id=? AND import_id=? AND status IN ('failed','blocked')`, nextStatus, requestSent, refreshResolution, now, s.tenant, actor, id)
	if err = checkedImportUpdate("retry_update", result, err); err != nil {
		return Job{}, err
	}
	if err := tx.Commit(); err != nil {
		// Never perform a second retry transition after losing its acknowledgement.
		check, cancel := context.WithTimeout(context.WithoutCancel(ctx), workerFinishTimeout)
		defer cancel()
		stored, checkErr := queryJob(check, s.db, metadataJobSelect+` WHERE tenant_id=? AND actor_id=? AND import_id=?
   AND history_hidden_at IS NULL AND status=? AND request_sent=? AND content_id='' AND error_code=''
   AND lease_token IS NULL AND lease_until IS NULL`, s.tenant, actor, id, nextStatus, requestSent)
		if checkErr == nil && stored.semanticsHash == row.semanticsHash && (stored.Document != nil) == (nextStatus == Downloading) {
			return publicJob(stored.Job), nil
		}
		return Job{}, importStoreError("retry_commit", err)
	}
	row.Status, row.RequestSent, row.ContentID, row.ErrorCode, row.LeaseToken, row.LeaseUntil, row.UpdatedAt = nextStatus, requestSent, "", "", "", time.Time{}, now
	if refreshResolution {
		row.Document = nil
	}
	return publicJob(row.Job), nil
}

type jobRow struct {
	Job
	semanticsHash string
	historyHidden bool
}

const jobSelect = `SELECT tenant_id,import_id,actor_id,owner_id,idempotency_key,semantics_hash,source_url,platform,rights,target_mp_appid,status,content_id,error_code,request_sent,resolution_json,lease_token,lease_until,created_at,updated_at,history_hidden_at IS NOT NULL AS history_hidden FROM content_import_jobs`

// Poll metadata retains snapshot presence for retry and only the primary
// media kind for choosing a manual editor after an XHS import fails.
const snapshotMetadata = `CASE
	WHEN resolution_json IS NULL THEN NULL
	WHEN platform='xiaohongshu' AND status IN ('failed','blocked') THEN
		JSON_OBJECT('source', JSON_OBJECT('media', JSON_ARRAY(JSON_OBJECT(
			'kind', JSON_UNQUOTE(JSON_EXTRACT(CONVERT(resolution_json USING utf8mb4), '$.source.media[0].kind'))
		))))
	ELSE '{}'
END AS resolution_json`

var metadataJobSelect = strings.Replace(jobSelect, "resolution_json", snapshotMetadata, 1)

type rowScanner interface{ Scan(...any) error }
type rowQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func queryJob(ctx context.Context, queryer rowQueryer, query string, args ...any) (jobRow, error) {
	return scanJob(queryer.QueryRowContext(ctx, query, args...))
}

func scanJob(scanner rowScanner) (jobRow, error) {
	row, payload, err := scanStoredJob(scanner)
	if err != nil {
		return jobRow{}, err
	}
	// A quarantined snapshot can itself be corrupt. The public metadata and
	// idempotency paths never interpret it or offer recovery. ReviewJob performs
	// full decoding and validation independently before any decision.
	switch row.Status {
	case Review, Reconciled, Removed:
		row.ContentID = ""
		return row, nil
	}
	if err := row.decodeSnapshot(payload); err != nil {
		return jobRow{}, err
	}
	return row, nil
}

// Check a prior receipt before decoding possibly damaged historical media.
func scanStoredJob(scanner rowScanner) (jobRow, []byte, error) {
	var row jobRow
	var payload []byte
	var leaseToken sql.NullString
	var leaseUntil sql.NullTime
	err := scanner.Scan(&row.Tenant, &row.ID, &row.Actor, &row.Owner, &row.Key, &row.semanticsHash, &row.URL, &row.Platform, &row.Rights, &row.TargetMPAppID, &row.Status, &row.ContentID, &row.ErrorCode, &row.RequestSent, &payload, &leaseToken, &leaseUntil, &row.CreatedAt, &row.UpdatedAt, &row.historyHidden)
	if err != nil {
		return jobRow{}, nil, err
	}
	if leaseToken.Valid {
		row.LeaseToken = leaseToken.String
	}
	if leaseUntil.Valid {
		row.LeaseUntil = leaseUntil.Time
	}
	return row, payload, nil
}

func (row *jobRow) decodeSnapshot(payload []byte) error {
	if len(payload) > maxResolutionBytes {
		return errors.New("resolution snapshot too large")
	}
	if len(payload) != 0 {
		row.Document = &Document{}
		if err := json.Unmarshal(payload, row.Document); err != nil {
			return errors.New("invalid resolution snapshot")
		}
	}
	return nil
}

func (s *SQLStore) validateRequest(request Request) (Request, string, error) {
	if request.Tenant != s.tenant || request.Actor <= 0 || !storeIDPattern.MatchString(request.Owner) || !storeIDPattern.MatchString(request.Key) || len(request.Key) < 8 || !targetAppPattern.MatchString(request.TargetMPAppID) || request.Rights != "own" && request.Rights != "authorized" {
		return Request{}, "", errInvalidRequest
	}
	normalized, platform, err := normalizeImportURL(request.URL)
	if err != nil || platform != request.Platform {
		return Request{}, "", errInvalidRequest
	}
	request.URL = normalized
	material := strings.Join([]string{string(request.Platform), request.URL, request.Owner, request.Rights, request.TargetMPAppID}, "\x00")
	hash := sha256.Sum256([]byte(material))
	return request, hex.EncodeToString(hash[:]), nil
}

func normalizeImportURL(raw string) (string, Platform, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Port() != "" && parsed.Port() != "443" {
		return "", "", errInvalidRequest
	}
	parsed.Scheme = "https"
	parsed.Host = strings.ToLower(parsed.Hostname())
	parsed.Fragment = ""
	parsed.RawQuery = parsed.Query().Encode()
	host := parsed.Hostname()
	var platform Platform
	switch {
	case host == "mp.weixin.qq.com" && (parsed.Path == "/s" || strings.HasPrefix(parsed.Path, "/s/")):
		platform = WechatArticle
	case host == "douyin.com" || strings.HasSuffix(host, ".douyin.com") || host == "iesdouyin.com" || strings.HasSuffix(host, ".iesdouyin.com"):
		platform = Douyin
	case host == "xiaohongshu.com" || strings.HasSuffix(host, ".xiaohongshu.com") || isXHSShortLinkHost(host):
		platform = Xiaohongshu
	case host == "channels.weixin.qq.com" && strings.HasPrefix(parsed.Path, "/s/"):
		platform = Channels
	case host == "weixin.qq.com" && strings.HasPrefix(parsed.Path, "/sph/"):
		platform = Channels
	default:
		return "", "", errInvalidRequest
	}
	normalized := parsed.String()
	if platform == Douyin {
		normalized = canonicalProviderURL(platform, parsed)
	}
	if platform == Xiaohongshu {
		link, err := ParseSourceLink(parsed.String())
		if err != nil {
			return "", "", errInvalidRequest
		}
		normalized = link.URL
	}
	if len(normalized) > 2048 {
		return "", "", errInvalidRequest
	}
	return normalized, platform, nil
}

func canRetryJob(job Job) bool {
	if job.Status != Failed && job.Status != Blocked {
		return false
	}
	if job.Document == nil {
		return !job.RequestSent || retryableConfigurationError(job.ErrorCode)
	}
	// A saved resolution normally avoids a second provider charge. An explicitly
	// retried expired-media error is the exception: Retry clears that stale
	// snapshot and queues one fresh resolution. Uncertain jobs never reach here.
	switch job.ErrorCode {
	case "download_failed", "partial_media", "import_failed", "draft_save_failed", "permission_revoked", "private_storage_required", "media_source_expired":
		return true
	}
	return false
}

func publicJob(job Job) Job {
	job.CanRetry = canRetryJob(job)
	if job.Status == Review || job.Status == Reconciled || job.Status == Removed {
		job.ContentID = ""
	}
	if job.Platform == Xiaohongshu && (job.Status == Failed || job.Status == Blocked) {
		if job.Document != nil && len(job.Document.Source.Media) > 0 {
			switch job.Document.Source.Media[0].Kind {
			case "video":
				job.ManualKind = "video"
			case "image":
				job.ManualKind = "gallery"
			}
		}
	}
	job.Tenant, job.Actor, job.Rights, job.Key, job.LeaseToken = "", 0, "", "", ""
	job.LeaseUntil, job.RequestSent, job.Document = time.Time{}, false, nil
	return job
}

func validTerminal(status, contentID, errorCode string) bool {
	switch status {
	case Ready:
		return storeIDPattern.MatchString(contentID) && errorCode == ""
	case Failed, Blocked, Uncertain:
		return contentID == "" && errorCodePattern.MatchString(errorCode)
	default:
		return false
	}
}

func retryableConfigurationError(code string) bool {
	return code == "provider_not_configured" || code == "browser_required" || code == "requires_login" || code == "capture_timeout" || code == "capture_failed" || code == "article_fetch_failed" || code == "xhs_page_fetch_failed"
}

func secureStoreToken() (string, error) {
	value := make([]byte, 24)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

func checkedImportUpdate(operation string, result sql.Result, err error) error {
	if err != nil {
		return importStoreError(operation, err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return importStoreError(operation+"_result", err)
	}
	if changed != 1 {
		return ErrConflict
	}
	return nil
}

func importStoreError(operation string, err error) error {
	log.Printf("[contentimport] store_op=%s error_type=%T", operation, err)
	return fmt.Errorf("%w: %s", ErrUnavailable, operation)
}
