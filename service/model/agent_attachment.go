package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

var (
	ErrAgentAttachmentNotFound = errors.New("attachment not found")
	ErrAgentAttachmentConflict = errors.New("attachment is in use or changing")
	ErrAgentAttachmentQuota    = errors.New("temporary attachment quota exceeded")
)

// AgentAttachmentRecord is internal metadata. Object keys never enter the
// mini-program DTO; private objects are accessed through short-lived signatures.
type AgentAttachmentRecord struct {
	AgentAttachment
	ObjectKey string
	// Transient reservation guard, not serialized or persisted.
	PendingPDFID int64 `json:"-"`
}

type AgentAttachmentModel struct{ DB *sql.DB }

func NewAgentAttachmentModel(db *sql.DB) *AgentAttachmentModel {
	return &AgentAttachmentModel{DB: db}
}

const agentAttachmentColumns = `a.id, a.attachment_no, a.user_id, a.conversation_id, a.run_id,
	a.oss_file_id, a.file_name, a.mime_type, a.file_size, a.sha256, a.file_kind,
	a.parse_status, COALESCE(a.openai_file_id, ''), a.openai_file_deleted_at,
	a.created_at, a.deleted_at, o.object_key`

type agentAttachmentScanner interface{ Scan(...any) error }

func scanAgentAttachment(row agentAttachmentScanner) (*AgentAttachmentRecord, error) {
	a := &AgentAttachmentRecord{}
	err := row.Scan(&a.ID, &a.AttachmentNo, &a.UserID, &a.ConversationID, &a.RunID,
		&a.OSSFileID, &a.FileName, &a.MIMEType, &a.FileSize, &a.SHA256, &a.FileKind,
		&a.ParseStatus, &a.OpenAIFileID, &a.OpenAIFileDeletedAt, &a.CreatedAt,
		&a.DeletedAt, &a.ObjectKey)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAgentAttachmentNotFound
	}
	return a, err
}

// Reserve records both pieces of metadata before COS is contacted. The user row
// serializes quota admissions, including simultaneous uploads on several nodes.
// Missing schema returns an error; this path never creates tables implicitly.
func (m *AgentAttachmentModel) Reserve(ctx context.Context, userID int64, conversationNo string, a *AgentAttachmentRecord, quota uint64) error {
	if m == nil || m.DB == nil {
		return fmt.Errorf("attachment database unavailable")
	}
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var owner int64
	if err := tx.QueryRowContext(ctx, "SELECT id FROM users WHERE id = ? FOR UPDATE", userID).Scan(&owner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAgentAttachmentNotFound
		}
		return err
	}
	var conversationID *int64
	if conversationNo != "" {
		var id int64
		err := tx.QueryRowContext(ctx, "SELECT id FROM agent_conversations WHERE conversation_no = ? AND user_id = ? AND status = 'active' FOR UPDATE", conversationNo, userID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAgentAttachmentNotFound
		}
		if err != nil {
			return err
		}
		conversationID = &id
	}
	// The PDF may have been submitted or deleted while it was rendering.
	// Recheck under the same transaction that admits the new private image.
	if a.PendingPDFID != 0 {
		var sourceID int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM agent_attachments WHERE id=? AND user_id=? AND conversation_id IS NULL AND run_id IS NULL AND parse_status='ready' AND deleted_at IS NULL AND file_kind='pdf' AND mime_type='application/pdf' FOR UPDATE`, a.PendingPDFID, userID).Scan(&sourceID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAgentAttachmentConflict
		}
		if err != nil {
			return err
		}
	}
	var used uint64
	// Failed deletions still consume quota until COS deletion succeeds.
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(SUM(file_size), 0) FROM agent_attachments WHERE user_id = ? AND run_id IS NULL AND parse_status <> 'deleted'", userID).Scan(&used); err != nil {
		return err
	}
	if a.FileSize > quota || used > quota-a.FileSize {
		return ErrAgentAttachmentQuota
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO oss_files
		(object_key, file_name, file_size, content_type, file_url, source_type, source_id, source_name, task_no)
		VALUES (?, ?, ?, ?, '', 'agent_input', ?, '', '')`, a.ObjectKey, a.FileName, a.FileSize, a.MIMEType, userID)
	if err != nil {
		return err
	}
	ossID, err := result.LastInsertId()
	if err != nil {
		return err
	}
	result, err = tx.ExecContext(ctx, `INSERT INTO agent_attachments
		(attachment_no, user_id, conversation_id, oss_file_id, file_name, mime_type, file_size, sha256, file_kind, parse_status)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'uploading')`, a.AttachmentNo, userID, conversationID, ossID, a.FileName, a.MIMEType, a.FileSize, a.SHA256, a.FileKind)
	if err != nil {
		return err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	a.ID, a.UserID, a.OSSFileID, a.ConversationID, a.ParseStatus = id, userID, ossID, conversationID, "uploading"
	return nil
}

func (m *AgentAttachmentModel) GetOwned(ctx context.Context, userID int64, no string) (*AgentAttachmentRecord, error) {
	if m == nil || m.DB == nil {
		return nil, fmt.Errorf("attachment database unavailable")
	}
	return scanAgentAttachment(m.DB.QueryRowContext(ctx, "SELECT "+agentAttachmentColumns+" FROM agent_attachments a JOIN oss_files o ON o.id=a.oss_file_id WHERE a.user_id=? AND a.attachment_no=?", userID, no))
}

func (m *AgentAttachmentModel) MarkReady(ctx context.Context, userID int64, no string) error {
	result, err := m.DB.ExecContext(ctx, "UPDATE agent_attachments SET parse_status='ready' WHERE user_id=? AND attachment_no=? AND parse_status='uploading' AND deleted_at IS NULL AND run_id IS NULL", userID, no)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrAgentAttachmentConflict
	}
	return nil
}

// Abandon is only used by the uploader after a failed COS write/finalization.
// Client deletion cannot race an active upload; it must use BeginDelete instead.
func (m *AgentAttachmentModel) Abandon(ctx context.Context, userID int64, no string) error {
	result, err := m.DB.ExecContext(ctx, "UPDATE agent_attachments SET parse_status='deleting', deleted_at=CURRENT_TIMESTAMP(3) WHERE user_id=? AND attachment_no=? AND parse_status='uploading' AND run_id IS NULL AND deleted_at IS NULL", userID, no)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrAgentAttachmentConflict
	}
	return nil
}

// BeginDelete makes the file unavailable before touching COS. Run admission
// must lock the same attachment row and require ready + deleted_at IS NULL.
func (m *AgentAttachmentModel) BeginDelete(ctx context.Context, userID int64, no string, expiredOnly bool) (*AgentAttachmentRecord, error) {
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	a, err := scanAgentAttachment(tx.QueryRowContext(ctx, "SELECT "+agentAttachmentColumns+" FROM agent_attachments a JOIN oss_files o ON o.id=a.oss_file_id WHERE a.user_id=? AND a.attachment_no=? FOR UPDATE", userID, no))
	if err != nil {
		return nil, err
	}
	if a.RunID != nil {
		return nil, ErrAgentAttachmentConflict
	}
	if a.ParseStatus == "deleted" || a.ParseStatus == "deleting" {
		return a, tx.Commit()
	}
	if !expiredOnly && a.ParseStatus != "ready" {
		return nil, ErrAgentAttachmentConflict
	}
	query := "UPDATE agent_attachments SET parse_status='deleting', deleted_at=CURRENT_TIMESTAMP(3) WHERE id=? AND run_id IS NULL AND deleted_at IS NULL"
	if expiredOnly {
		query += " AND ((parse_status IN ('uploading','pending') AND created_at < CURRENT_TIMESTAMP(3) - INTERVAL 1 HOUR) OR (parse_status='ready' AND created_at < CURRENT_TIMESTAMP(3) - INTERVAL 24 HOUR))"
	}
	result, err := tx.ExecContext(ctx, query, a.ID)
	if err != nil {
		return nil, err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if changed != 1 {
		return nil, ErrAgentAttachmentConflict
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	a.ParseStatus = "deleting"
	return a, nil
}

func (m *AgentAttachmentModel) FinishDelete(ctx context.Context, userID int64, no string) error {
	_, err := m.DB.ExecContext(ctx, "UPDATE agent_attachments SET parse_status='deleted' WHERE user_id=? AND attachment_no=? AND run_id IS NULL AND parse_status='deleting' AND deleted_at IS NOT NULL", userID, no)
	return err
}

func (m *AgentAttachmentModel) CleanupCandidates(ctx context.Context, limit int) ([]*AgentAttachmentRecord, error) {
	return m.CleanupCandidatesAfter(ctx, 0, limit)
}

// CleanupCandidatesAfter scans eligible rows in stable primary-key order.
// The caller may wrap to zero after reaching the end; expiry is still based on
// created_at, never on a retry timestamp or the logical deletion timestamp.
func (m *AgentAttachmentModel) CleanupCandidatesAfter(ctx context.Context, afterID int64, limit int) ([]*AgentAttachmentRecord, error) {
	if m == nil || m.DB == nil {
		return nil, fmt.Errorf("attachment database unavailable")
	}
	if afterID < 0 {
		afterID = 0
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := m.DB.QueryContext(ctx, "SELECT "+agentAttachmentColumns+` FROM agent_attachments a JOIN oss_files o ON o.id=a.oss_file_id
		WHERE a.id > ? AND a.run_id IS NULL AND (a.parse_status='deleting' OR
		(a.deleted_at IS NULL AND ((a.parse_status IN ('uploading','pending') AND a.created_at < CURRENT_TIMESTAMP(3) - INTERVAL 1 HOUR) OR
		(a.parse_status='ready' AND a.created_at < CURRENT_TIMESTAMP(3) - INTERVAL 24 HOUR))))
		ORDER BY a.id LIMIT ?`, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []*AgentAttachmentRecord
	for rows.Next() {
		a, err := scanAgentAttachment(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, a)
	}
	return items, rows.Err()
}
