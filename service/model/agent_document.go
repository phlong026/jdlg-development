package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	ErrAgentDocumentNotFound = errors.New("agent document not found")
	ErrAgentDocumentInvalid  = errors.New("invalid agent document")
	ErrAgentDocumentConflict = errors.New("agent document version conflict")
)

var agentDocumentNoPattern = regexp.MustCompile(`^doc_[0-9a-f]{32}$`)
var agentDocumentObjectPattern = regexp.MustCompile(`^(?:[A-Za-z0-9_-]+/)*agent/documents/([1-9][0-9]*)/([1-9][0-9]*)/([1-9][0-9]*)/([0-9a-f]{64})\.(pdf|png)$`)

const (
	// AgentDocumentMaxPDFBytes bounds a download of one assembled proposal PDF.
	AgentDocumentMaxPDFBytes = 64 << 20
	// AgentDocumentListLimit bounds one conversation snapshot on phone clients.
	AgentDocumentListLimit = 6
)

// AgentDocumentInput is the trusted metadata a build_document tool supplies
// after the PDF and its cover were stored in private object storage.
type AgentDocumentInput struct {
	UserID, RunID, ConversationID int64
	LeaseOwner                    string
	Title                         string
	PDF, Cover                    AgentStoredObject
	ParentDocumentNo              string
}

// AgentDocument is the public, versioned record of one assembled document.
type AgentDocument struct {
	DocumentNo       string
	ConversationID   int64
	RunID            int64
	UserID           int64
	VersionNo        uint32
	ParentDocumentNo string
	Title            string
	ObjectKey        string
	CoverObjectKey   string
	CreatedAt        string
}

type AgentDocumentModel struct{ DB *sql.DB }

func NewAgentDocumentModel(db *sql.DB) *AgentDocumentModel { return &AgentDocumentModel{DB: db} }

func IsAgentDocumentNo(value string) bool { return agentDocumentNoPattern.MatchString(value) }

// IsAgentDocumentObjectKey reports whether key names a private proposal
// object (PDF or cover) under a user's conversation and run.
func IsAgentDocumentObjectKey(key string) bool {
	return len(key) <= 512 && agentDocumentObjectPattern.MatchString(key)
}

// OwnsPDF verifies the storage binding independently of the row owner.
// ProposalPublisher uses the producing run ID, not the display version.
func (d *AgentDocument) OwnsPDF() bool {
	if d == nil || len(d.ObjectKey) > 512 {
		return false
	}
	parts := agentDocumentObjectPattern.FindStringSubmatch(d.ObjectKey)
	return parts != nil && parts[1] == strconv.FormatInt(d.UserID, 10) && parts[2] == strconv.FormatInt(d.ConversationID, 10) && parts[3] == strconv.FormatInt(d.RunID, 10) && parts[5] == "pdf"
}

func validateDocumentObject(object AgentStoredObject, userID int64, wantPDF bool) error {
	parts := agentDocumentObjectPattern.FindStringSubmatch(object.ObjectKey)
	if parts == nil || len(object.ObjectKey) > 512 || parts[1] != strconv.FormatInt(userID, 10) ||
		object.Size <= 0 || object.Size > AgentDocumentMaxPDFBytes || !agentRunDigestPattern.MatchString(object.SHA256) || parts[4] != object.SHA256 {
		return ErrAgentDocumentInvalid
	}
	// parts[1]=user, [2]=conversation, [3]=run, [4]=hash, [5]=extension.
	if wantPDF && (parts[5] != "pdf" || object.MIMEType != "application/pdf") {
		return ErrAgentDocumentInvalid
	}
	if !wantPDF && (parts[5] != "png" || object.MIMEType != "image/png") {
		return ErrAgentDocumentInvalid
	}
	return nil
}

// A parent document is server-owned revision intent. Ordinary document runs
// cannot gain revision semantics merely by supplying a well-formed parent ID.
func agentDocumentSpatialRevisionRun(prompt string, parentRun sql.NullInt64) bool {
	if strings.HasPrefix(prompt, "空间核验 ") {
		parts := strings.Fields(prompt)
		if len(parts) != 4 || len(parts[1]) != 32 || strings.Trim(parts[1], "0123456789abcdef") != "" {
			return false
		}
		count, countErr := strconv.Atoi(parts[2])
		stones, stonesErr := strconv.ParseInt(parts[3], 10, 64)
		return countErr == nil && stonesErr == nil && count >= 0 && count <= 3 && stones >= 0 &&
			strconv.Itoa(count) == parts[2] && strconv.FormatInt(stones, 10) == parts[3]
	}
	return parentRun.Valid && parentRun.Int64 > 0 && (prompt == "继续核验空间" || prompt == "重新编排方案册")
}

// Spatial revisions are private until the same Run reaches completed with a
// terminal, server-validated receipt naming this child and its completed
// review. Other documents retain their historical visibility semantics.
const agentDocumentVisibleSQL = `(d.parent_document_no IS NULL OR NOT EXISTS (
	SELECT 1 FROM agent_runs spatial_run WHERE spatial_run.id=d.run_id AND spatial_run.user_id=d.user_id AND spatial_run.conversation_id=d.conversation_id
	AND (spatial_run.user_prompt LIKE '空间核验 %' OR (spatial_run.parent_run_id IS NOT NULL AND spatial_run.user_prompt IN ('继续核验空间','重新编排方案册')))
) OR EXISTS (
	SELECT 1 FROM agent_runs confirmed_run JOIN agent_messages confirmed_message
	  ON confirmed_message.run_id=confirmed_run.id AND confirmed_message.user_id=confirmed_run.user_id
	 AND confirmed_message.conversation_id=confirmed_run.conversation_id AND confirmed_message.role='assistant'
	WHERE confirmed_run.id=d.run_id AND confirmed_run.user_id=d.user_id AND confirmed_run.conversation_id=d.conversation_id
	  AND confirmed_run.status='completed' AND JSON_VALID(confirmed_message.content_json)
	  AND JSON_UNQUOTE(JSON_EXTRACT(confirmed_message.content_json,'$.document_no'))=d.document_no
	  AND CAST(JSON_UNQUOTE(JSON_EXTRACT(confirmed_message.content_json,'$.last_run')) AS UNSIGNED)=d.run_id
	  AND EXISTS (SELECT 1 FROM agent_runs design_run
	    WHERE design_run.id=CAST(JSON_UNQUOTE(JSON_EXTRACT(confirmed_message.content_json,'$.design_version')) AS UNSIGNED)
	      AND design_run.user_id=d.user_id AND design_run.conversation_id=d.conversation_id AND design_run.id<=d.run_id)
	  AND JSON_UNQUOTE(JSON_EXTRACT(confirmed_message.content_json,'$.spatial_review.status'))='completed'
))`

func (m *AgentDocumentModel) Ensure(ctx context.Context, in AgentDocumentInput) (*AgentDocument, error) {
	if m == nil || m.DB == nil || ctx == nil || in.UserID <= 0 || in.RunID <= 0 || in.ConversationID <= 0 ||
		in.LeaseOwner == "" || len(in.LeaseOwner) > 128 || in.Title == "" || len(in.Title) > 255 || !utf8.ValidString(in.Title) ||
		(in.ParentDocumentNo != "" && !agentDocumentNoPattern.MatchString(in.ParentDocumentNo)) ||
		validateDocumentObject(in.PDF, in.UserID, true) != nil || validateDocumentObject(in.Cover, in.UserID, false) != nil {
		return nil, ErrAgentDocumentInvalid
	}
	// Stable identity: one document per (run, purpose). Replay returns the
	// frozen record without writing anything.
	seed := sha256.Sum256([]byte(strconv.FormatInt(in.RunID, 10) + ":" + in.PDF.SHA256 + ":" + in.Cover.SHA256))
	no := "doc_" + hex.EncodeToString(seed[:])[:32]
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// The conversation and run must be owned by this user and still leased.
	var status, leaseOwner, taskNo, prompt string
	var parentRun sql.NullInt64
	if err := tx.QueryRowContext(ctx, "SELECT status FROM agent_conversations WHERE id=? AND user_id=? FOR UPDATE", in.ConversationID, in.UserID).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAgentDocumentNotFound
		}
		return nil, err
	}
	var owner, conversationID int64
	if err := tx.QueryRowContext(ctx, "SELECT user_id,conversation_id,status,COALESCE(lease_owner,''),task_no,user_prompt,parent_run_id FROM agent_runs WHERE id=? FOR UPDATE", in.RunID).
		Scan(&owner, &conversationID, &status, &leaseOwner, &taskNo, &prompt, &parentRun); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAgentDocumentNotFound
		}
		return nil, err
	}
	if owner != in.UserID || conversationID != in.ConversationID || leaseOwner != in.LeaseOwner || AgentRunTerminal(status) {
		return nil, ErrAgentRunLeaseLost
	}
	spatialRevision := agentDocumentSpatialRevisionRun(prompt, parentRun)
	if spatialRevision && in.ParentDocumentNo == "" {
		return nil, ErrAgentDocumentInvalid
	}
	var fresh bool
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(lease_owner=? AND lease_until>CURRENT_TIMESTAMP(3),FALSE) FROM agent_runs WHERE id=?", in.LeaseOwner, in.RunID).Scan(&fresh); err != nil || !fresh {
		if err != nil {
			return nil, err
		}
		return nil, ErrAgentRunLeaseLost
	}
	// A renderer may embed creation metadata, so content hashes are not a safe
	// retry identity. Do this only after authenticating the live lease: a stale
	// worker must not use an old receipt to bypass run ownership checks.
	if existing, err := m.scanTx(ctx, tx, " WHERE run_id=? AND user_id=? AND conversation_id=? ORDER BY version_no DESC LIMIT 1", in.RunID, in.UserID, in.ConversationID); err == nil {
		if existing.Title != in.Title || existing.ParentDocumentNo != in.ParentDocumentNo {
			return nil, ErrAgentDocumentConflict
		}
		return existing, nil
	} else if !errors.Is(err, ErrAgentDocumentNotFound) {
		return nil, err
	}
	if in.ParentDocumentNo != "" {
		parent, err := m.scanVisibleTx(ctx, tx, in.UserID, in.ConversationID, in.ParentDocumentNo)
		if err != nil || parent == nil || parent.DocumentNo != in.ParentDocumentNo || parent.RunID == in.RunID {
			return nil, ErrAgentDocumentConflict
		}
	}
	if existing, err := m.scanTx(ctx, tx, " WHERE document_no=? AND user_id=? AND conversation_id=?", no, in.UserID, in.ConversationID); err == nil {
		if existing.Title != in.Title || existing.ParentDocumentNo != in.ParentDocumentNo || existing.ObjectKey != in.PDF.ObjectKey || existing.CoverObjectKey != in.Cover.ObjectKey {
			return nil, ErrAgentDocumentConflict
		}
		return existing, nil
	} else if !errors.Is(err, ErrAgentDocumentNotFound) {
		return nil, err
	}
	// Version grows per conversation; an older version stays in the table.
	var version uint32
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(version_no),0)+1 FROM agent_documents WHERE conversation_id=? AND user_id=?", in.ConversationID, in.UserID).Scan(&version); err != nil {
		return nil, err
	}
	pdfID, err := insertDocumentOSS(ctx, tx, in.UserID, in.RunID, no, in.Title, "application/pdf", in.PDF.ObjectKey, in.PDF.Size)
	if err != nil {
		return nil, err
	}
	coverID, err := insertDocumentOSS(ctx, tx, in.UserID, in.RunID, no, in.Title+" · 封面", in.Cover.MIMEType, in.Cover.ObjectKey, in.Cover.Size)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO agent_documents(document_no,conversation_id,run_id,user_id,version_no,parent_document_no,title,object_key,object_size,object_sha256,cover_object_key,cover_size,cover_sha256,oss_file_id,cover_oss_file_id)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, no, in.ConversationID, in.RunID, in.UserID, version, nullableString(in.ParentDocumentNo), in.Title,
		in.PDF.ObjectKey, in.PDF.Size, in.PDF.SHA256, in.Cover.ObjectKey, in.Cover.Size, in.Cover.SHA256, pdfID, coverID); err != nil {
		return nil, err
	}
	if err := appendAgentRunEvents(ctx, tx, in.RunID, []AgentEventInput{agentRunEvent("document.created", struct {
		DocumentNo string `json:"document_no"`
		VersionNo  uint32 `json:"version_no"`
		Title      string `json:"title"`
	}{no, version, in.Title})}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	notifyAgentRunEvents(m.DB, in.UserID, taskNo)
	return m.getOwned(ctx, in.UserID, in.ConversationID, no, false)
}

// FindByRun returns a user-visible immutable publication for one build Run.
// A pending spatial child stays hidden until its terminal receipt confirms the
// switch. Worker recovery uses FindAnyByRun instead.
func (m *AgentDocumentModel) FindByRun(ctx context.Context, userID, conversationID, runID int64) (*AgentDocument, error) {
	if m == nil || m.DB == nil || userID <= 0 || conversationID <= 0 || runID <= 0 {
		return nil, ErrAgentDocumentNotFound
	}
	return m.scan(m.DB.QueryRowContext(ctx, "SELECT "+agentDocumentQualifiedColumns+" FROM agent_documents d WHERE d.run_id=? AND d.user_id=? AND d.conversation_id=? AND "+agentDocumentVisibleSQL+" ORDER BY d.version_no DESC LIMIT 1", runID, userID, conversationID))
}

// FindAnyByRun is the narrow worker recovery surface. It may return a pending
// spatial child, but never crosses its user or conversation binding.
func (m *AgentDocumentModel) FindAnyByRun(ctx context.Context, userID, conversationID, runID int64) (*AgentDocument, error) {
	if m == nil || m.DB == nil || userID <= 0 || conversationID <= 0 || runID <= 0 {
		return nil, ErrAgentDocumentNotFound
	}
	return m.scan(m.DB.QueryRowContext(ctx, "SELECT "+agentDocumentColumns+" FROM agent_documents WHERE run_id=? AND user_id=? AND conversation_id=? ORDER BY version_no DESC LIMIT 1", runID, userID, conversationID))
}

func insertDocumentOSS(ctx context.Context, tx *sql.Tx, userID, runID int64, no, title, mime, key string, size int64) (int64, error) {
	result, err := tx.ExecContext(ctx, `INSERT INTO oss_files(object_key,file_name,file_size,content_type,file_url,source_type,source_id,source_name,task_no,created_at,updated_at)
		VALUES(?,?,?,?,'','agent_document',?,'',?,NOW(),NOW())`, key, title, size, mime, userID, strconv.FormatInt(runID, 10))
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// GetOwned returns one document only to its user and conversation.
func (m *AgentDocumentModel) GetOwned(ctx context.Context, userID, conversationID int64, documentNo string) (*AgentDocument, error) {
	return m.getOwned(ctx, userID, conversationID, documentNo, true)
}

func (m *AgentDocumentModel) getOwned(ctx context.Context, userID, conversationID int64, documentNo string, visibleOnly bool) (*AgentDocument, error) {
	if m == nil || m.DB == nil || userID <= 0 || conversationID <= 0 || !agentDocumentNoPattern.MatchString(documentNo) {
		return nil, ErrAgentDocumentNotFound
	}
	query := "SELECT " + agentDocumentQualifiedColumns + " FROM agent_documents d WHERE d.document_no=? AND d.user_id=? AND d.conversation_id=?"
	if visibleOnly {
		query += " AND " + agentDocumentVisibleSQL
	}
	return m.scan(m.DB.QueryRowContext(ctx, query, documentNo, userID, conversationID))
}

// GetOwnedByUser returns one document to its owner without requiring the
// conversation id: the download endpoint authorizes by logged-in user only.
func (m *AgentDocumentModel) GetOwnedByUser(ctx context.Context, userID int64, documentNo string) (*AgentDocument, error) {
	if m == nil || m.DB == nil || userID <= 0 || !agentDocumentNoPattern.MatchString(documentNo) {
		return nil, ErrAgentDocumentNotFound
	}
	return m.scan(m.DB.QueryRowContext(ctx, "SELECT "+agentDocumentQualifiedColumns+" FROM agent_documents d WHERE d.document_no=? AND d.user_id=? AND "+agentDocumentVisibleSQL, documentNo, userID))
}

// ListOwned returns a conversation's documents, newest version first.
func (m *AgentDocumentModel) ListOwned(ctx context.Context, userID, conversationID int64) ([]AgentDocument, error) {
	return m.listOwned(ctx, userID, conversationID, false)
}

func (m *AgentDocumentModel) ListOwnedBooklets(ctx context.Context, userID, conversationID int64) ([]AgentDocument, error) {
	return m.listOwned(ctx, userID, conversationID, true)
}

func (m *AgentDocumentModel) listOwned(ctx context.Context, userID, conversationID int64, bookletsOnly bool) ([]AgentDocument, error) {
	if m == nil || m.DB == nil || userID <= 0 || conversationID <= 0 {
		return nil, ErrAgentDocumentNotFound
	}
	query := "SELECT " + agentDocumentQualifiedColumns + " FROM agent_documents d WHERE d.user_id=? AND d.conversation_id=? AND " + agentDocumentVisibleSQL
	if bookletsOnly {
		// The server records the tool step before publication. Filter before
		// LIMIT so mixed conversations still retain six actual booklets.
		query += " AND NOT EXISTS (SELECT 1 FROM agent_run_steps s WHERE s.run_id=d.run_id AND s.tool_name='build_report')"
	}
	rows, err := m.DB.QueryContext(ctx, query+" ORDER BY version_no DESC LIMIT ?", userID, conversationID, AgentDocumentListLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentDocument{}
	for rows.Next() {
		doc, err := scanAgentDocument(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *doc)
	}
	return out, rows.Err()
}

const agentDocumentColumns = `document_no,conversation_id,run_id,user_id,version_no,COALESCE(parent_document_no,''),title,object_key,cover_object_key,created_at`
const agentDocumentQualifiedColumns = `d.document_no,d.conversation_id,d.run_id,d.user_id,d.version_no,COALESCE(d.parent_document_no,''),d.title,d.object_key,d.cover_object_key,d.created_at`

type documentScanner interface{ Scan(...any) error }

func (m *AgentDocumentModel) scanTx(ctx context.Context, tx *sql.Tx, where string, args ...any) (*AgentDocument, error) {
	return scanAgentDocument(tx.QueryRowContext(ctx, "SELECT "+agentDocumentColumns+" FROM agent_documents"+where, args...))
}

func (m *AgentDocumentModel) scanVisibleTx(ctx context.Context, tx *sql.Tx, userID, conversationID int64, documentNo string) (*AgentDocument, error) {
	return scanAgentDocument(tx.QueryRowContext(ctx, "SELECT "+agentDocumentQualifiedColumns+" FROM agent_documents d WHERE d.document_no=? AND d.user_id=? AND d.conversation_id=? AND "+agentDocumentVisibleSQL,
		documentNo, userID, conversationID))
}

func (m *AgentDocumentModel) scan(row documentScanner) (*AgentDocument, error) {
	return scanAgentDocument(row)
}

func scanAgentDocument(row documentScanner) (*AgentDocument, error) {
	d := &AgentDocument{}
	var created string
	err := row.Scan(&d.DocumentNo, &d.ConversationID, &d.RunID, &d.UserID, &d.VersionNo, &d.ParentDocumentNo, &d.Title, &d.ObjectKey, &d.CoverObjectKey, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAgentDocumentNotFound
	}
	if err != nil || !agentDocumentNoPattern.MatchString(d.DocumentNo) || d.Title == "" || d.ObjectKey == "" || d.CoverObjectKey == "" {
		return nil, ErrAgentDocumentNotFound
	}
	d.CreatedAt = created
	return d, nil
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}
