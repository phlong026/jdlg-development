package model

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const MaxMaterialPDFBytes = 12 << 20

var (
	ErrMaterialVersionConflict = errors.New("design version changed or save is still pending")
	ErrMaterialVersionStale    = errors.New("private design version baseline is stale and request was not reserved")
	ErrMaterialVersionQuota    = errors.New("private design-version quota reached")
)

type MaterialHistoryModel struct{ DB *sql.DB }

func NewMaterialHistoryModel(db *sql.DB) *MaterialHistoryModel { return &MaterialHistoryModel{DB: db} }

type MaterialVersionRecord struct {
	Version                                            uint32
	RequestID, CommandSHA, SourceSHA, PDFSHA, ObjectID string
	Size                                               int64
	Manifest                                           []byte
	Ready                                              bool
	CreatedAt                                          time.Time
}

type MaterialVersionListItem struct {
	Version      uint32    `json:"version"`
	CreatedAt    time.Time `json:"created_at"`
	SourceStatus string    `json:"source_status,omitempty"`
}

const materialVersionColumns = "v.version_no,v.request_id,v.command_sha,v.source_sha,v.pdf_sha,v.object_id,v.pdf_bytes,v.manifest,v.ready,v.created_at"
const materialVersionScope = ` FROM agent_material_versions v JOIN agent_conversations c ON c.id=v.conversation_id AND c.user_id=v.user_id
 WHERE v.user_id=? AND c.conversation_no=? AND c.status='active'`

// Ready is read-only. Registration must not run DDL or touch existing data.
func (m *MaterialHistoryModel) Ready(ctx context.Context) bool {
	if m == nil || m.DB == nil {
		return false
	}
	for _, check := range []string{"SELECT user_id FROM agent_material_version_owner LIMIT 0", "SELECT " + materialVersionColumns + " FROM agent_material_versions v LIMIT 0"} {
		rows, err := m.DB.QueryContext(ctx, check)
		if err != nil {
			return false
		}
		rows.Close()
	}
	const tables = "TABLE_SCHEMA=DATABASE() AND TABLE_NAME IN ('agent_material_version_owner','agent_material_versions')"
	var transactional int
	if err := m.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.TABLES WHERE "+tables+" AND ENGINE='InnoDB'").Scan(&transactional); err != nil || transactional != 2 {
		return false
	}
	rows, err := m.DB.QueryContext(ctx, `SELECT TABLE_NAME,INDEX_NAME,GROUP_CONCAT(COLUMN_NAME ORDER BY SEQ_IN_INDEX SEPARATOR ',')
	 FROM information_schema.STATISTICS WHERE `+tables+` AND NON_UNIQUE=0
	 GROUP BY TABLE_NAME,INDEX_NAME HAVING COUNT(COLUMN_NAME)=COUNT(*) AND COUNT(SUB_PART)=0`)
	if err != nil {
		return false
	}
	defer rows.Close()
	required := map[string]bool{
		"agent_material_version_owner:PRIMARY:user_id":                                           false,
		"agent_material_versions:PRIMARY:user_id,conversation_id,version_no":                     false,
		"agent_material_versions:uk_material_version_request:user_id,conversation_id,request_id": false,
		"agent_material_versions:uk_material_version_object:object_id":                           false,
	}
	for rows.Next() {
		var table, index, cols string
		if err := rows.Scan(&table, &index, &cols); err != nil {
			return false
		}
		key := table + ":" + index + ":" + cols
		if _, needed := required[key]; needed {
			required[key] = true
		}
	}
	if rows.Err() != nil {
		return false
	}
	for _, present := range required {
		if !present {
			return false
		}
	}

	return true
}

func (m *MaterialHistoryModel) ByRequest(ctx context.Context, owner int64, conv, id string) (*MaterialVersionRecord, error) {
	r, err := scanMaterialVersion(m.DB.QueryRowContext(ctx, "SELECT "+materialVersionColumns+materialVersionScope+" AND v.request_id=?", owner, conv, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (m *MaterialHistoryModel) Get(ctx context.Context, owner int64, conv string, ver uint32) (MaterialVersionRecord, error) {
	r, err := scanMaterialVersion(m.DB.QueryRowContext(ctx, "SELECT "+materialVersionColumns+materialVersionScope+" AND v.version_no=? AND v.ready=1", owner, conv, ver))
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrAgentRunNotFound
	}
	return r, err
}

func (m *MaterialHistoryModel) List(ctx context.Context, owner int64, conv string, before uint32) ([]MaterialVersionListItem, error) {
	if !agentConversationNo.MatchString(conv) || owner < 1 {
		return nil, ErrAgentRunInvalid
	}
	var exists int
	if err := m.DB.QueryRowContext(ctx, "SELECT 1 FROM agent_conversations WHERE user_id=? AND conversation_no=? AND status='active'", owner, conv).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAgentRunNotFound
		}
		return nil, err
	}
	query := "SELECT v.version_no,v.created_at" + materialVersionScope + " AND v.ready=1"
	args := []any{owner, conv}
	if before > 0 {
		query += " AND v.version_no<?"
		args = append(args, before)
	}
	rows, err := m.DB.QueryContext(ctx, query+" ORDER BY v.version_no DESC LIMIT 7", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]MaterialVersionListItem, 0, 7)
	for rows.Next() {
		var item MaterialVersionListItem
		if err = rows.Scan(&item.Version, &item.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}

func scanMaterialVersion(row interface{ Scan(...any) error }) (MaterialVersionRecord, error) {
	var r MaterialVersionRecord
	err := row.Scan(&r.Version, &r.RequestID, &r.CommandSHA, &r.SourceSHA, &r.PDFSHA, &r.ObjectID, &r.Size, &r.Manifest, &r.Ready, &r.CreatedAt)
	return r, err
}

// Reserve serializes by owner in MySQL across processes. Pending counts toward
// caps and blocks sibling branches in its conversation; only the same command
// can resume it. Never keep this DB transaction open during PDF/COS IO.
func (m *MaterialHistoryModel) Reserve(ctx context.Context, owner int64, conv string, want MaterialVersionRecord, maxCount int, maxBytes int64) (MaterialVersionRecord, error) {
	if owner < 1 || !agentConversationNo.MatchString(conv) || want.Version < 1 || want.Size < 1 ||
		want.Size > MaxMaterialPDFBytes || len(want.Manifest) < 2 || len(want.Manifest) > 16<<10 ||
		maxCount < 1 || maxCount > 64 || maxBytes < 1 || maxBytes > 512<<20 {
		return MaterialVersionRecord{}, ErrAgentRunInvalid
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return MaterialVersionRecord{}, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO agent_material_version_owner(user_id) VALUES (?) ON DUPLICATE KEY UPDATE user_id=user_id", owner); err != nil {
		return MaterialVersionRecord{}, err
	}
	var convID int64
	if err = tx.QueryRowContext(ctx, "SELECT id FROM agent_conversations WHERE user_id=? AND conversation_no=? AND status='active' FOR UPDATE", owner, conv).Scan(&convID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = ErrAgentRunNotFound
		}
		return MaterialVersionRecord{}, err
	}
	r, err := scanMaterialVersion(tx.QueryRowContext(ctx, "SELECT "+materialVersionColumns+" FROM agent_material_versions v WHERE user_id=? AND conversation_id=? AND request_id=?", owner, convID, want.RequestID))
	if err == nil {
		if r.CommandSHA != want.CommandSHA {
			return MaterialVersionRecord{}, ErrMaterialVersionConflict
		}
		return r, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return MaterialVersionRecord{}, err
	}
	var prior uint32
	var ready bool
	err = tx.QueryRowContext(ctx, "SELECT version_no,ready FROM agent_material_versions WHERE user_id=? AND conversation_id=? ORDER BY version_no DESC LIMIT 1", owner, convID).Scan(&prior, &ready)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return MaterialVersionRecord{}, err
	}
	// Only the absence of this exact owner/conversation request under the
	// reservation locks, plus a demonstrably newer READY version, lets the
	// client safely discard a draft. Pending or future versions stay ambiguous.
	if ready && prior > want.Version-1 {
		return MaterialVersionRecord{}, ErrMaterialVersionStale
	}
	if want.Version-1 != prior || (prior > 0 && !ready) {
		return MaterialVersionRecord{}, ErrMaterialVersionConflict
	}
	var count int
	var bytes int64
	if err = tx.QueryRowContext(ctx, "SELECT COUNT(*),COALESCE(SUM(pdf_bytes),0) FROM agent_material_versions WHERE user_id=?", owner).Scan(&count, &bytes); err != nil {
		return MaterialVersionRecord{}, err
	}
	if count >= maxCount || want.Size > maxBytes-bytes {
		return MaterialVersionRecord{}, ErrMaterialVersionQuota
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_material_versions
 (user_id,conversation_id,version_no,request_id,command_sha,source_sha,pdf_sha,object_id,pdf_bytes,manifest)
 VALUES(?,?,?,?,?,?,?,?,?,?)`, owner, convID, want.Version, want.RequestID, want.CommandSHA, want.SourceSHA, want.PDFSHA, want.ObjectID, want.Size, string(want.Manifest))
	if err != nil {
		return MaterialVersionRecord{}, err
	}
	r, err = scanMaterialVersion(tx.QueryRowContext(ctx, "SELECT "+materialVersionColumns+" FROM agent_material_versions v WHERE user_id=? AND conversation_id=? AND version_no=?", owner, convID, want.Version))
	if err != nil {
		return MaterialVersionRecord{}, err
	}
	return r, tx.Commit()
}

func (m *MaterialHistoryModel) Publish(ctx context.Context, owner int64, conv string, r MaterialVersionRecord) error {
	changed, err := m.DB.ExecContext(ctx, `UPDATE agent_material_versions v JOIN agent_conversations c ON c.id=v.conversation_id AND c.user_id=v.user_id
 SET v.ready=1 WHERE c.conversation_no=? AND c.status='active' AND v.user_id=? AND v.version_no=? AND v.request_id=?
 AND v.source_sha=? AND v.pdf_sha=? AND v.object_id=? AND v.pdf_bytes=? AND v.ready=0`, conv, owner, r.Version, r.RequestID, r.SourceSHA, r.PDFSHA, r.ObjectID, r.Size)
	if err != nil {
		return err
	}
	n, err := changed.RowsAffected()
	if err != nil || n == 1 {
		return err
	}
	existing, err := m.Get(ctx, owner, conv, r.Version)
	if err == nil && existing.RequestID == r.RequestID && existing.SourceSHA == r.SourceSHA &&
		existing.PDFSHA == r.PDFSHA && existing.ObjectID == r.ObjectID && existing.Size == r.Size {
		return nil
	}
	if err != nil {
		return err
	}
	return ErrMaterialVersionConflict
}
