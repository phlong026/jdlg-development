package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"
)

const AgentPageBookManifestMaxBytes = 2 << 20

// AgentPageBookEdition is a private, immutable publication receipt. Manifest
// contains only the public page-book projection and never storage paths.
type AgentPageBookEdition struct {
	Key      string
	Title    string
	PDF      AgentStoredObject
	Manifest []byte
	Version  int
}

type AgentPageBookModel struct {
	DB        *sql.DB
	worker    *sql.Conn
	workerRun int64
}

func NewAgentPageBookModel(db *sql.DB) *AgentPageBookModel { return &AgentPageBookModel{DB: db} }

// Ready checks the manual migrations without creating tables. Missing columns,
// nontransactional tables or prefix-only uniqueness cannot safely coordinate
// concurrent recovery and publication.
func (m *AgentPageBookModel) Ready(ctx context.Context) error {
	if m == nil || m.DB == nil {
		return ErrAgentRunInvalid
	}
	for _, query := range []string{
		"SELECT id," + agentPageBookColumns + ",created_at FROM agent_page_book_editions LIMIT 0",
		"SELECT run_id,user_id,conversation_id,generation,journal_json,journal_sha256,updated_at FROM agent_page_book_workspaces LIMIT 0",
	} {
		rows, err := m.DB.QueryContext(ctx, query)
		if err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
	}
	var keys int
	err := m.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM (
		SELECT s.TABLE_NAME,s.INDEX_NAME,GROUP_CONCAT(s.COLUMN_NAME ORDER BY s.SEQ_IN_INDEX) AS columns_list
		FROM information_schema.STATISTICS s
		JOIN information_schema.TABLES t ON t.TABLE_SCHEMA=s.TABLE_SCHEMA AND t.TABLE_NAME=s.TABLE_NAME
		WHERE s.TABLE_SCHEMA=DATABASE() AND t.ENGINE='InnoDB' AND s.NON_UNIQUE=0
		  AND s.TABLE_NAME IN ('agent_page_book_editions','agent_page_book_workspaces')
		GROUP BY s.TABLE_NAME,s.INDEX_NAME
		HAVING COUNT(s.COLUMN_NAME)=COUNT(*) AND COUNT(s.SUB_PART)=0
	) idx WHERE (TABLE_NAME,INDEX_NAME,columns_list) IN (
		('agent_page_book_editions','PRIMARY','id'),
		('agent_page_book_editions','uk_agent_page_book_key','run_id,edition_key'),
		('agent_page_book_editions','uk_agent_page_book_version','run_id,version_no'),
		('agent_page_book_workspaces','PRIMARY','run_id'))`).Scan(&keys)
	if err != nil {
		return err
	}
	if keys != 4 {
		return errors.New("page book tables lack required InnoDB keys")
	}
	return nil
}

func validPageBookManifest(raw []byte) bool {
	if len(raw) == 0 || len(raw) > AgentPageBookManifestMaxBytes || !json.Valid(raw) {
		return false
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return false
	}
	root, ok := value.(map[string]any)
	if !ok || !publicPageBookJSON(root) {
		return false
	}
	// A failed source Run may still publish after page-level recovery. The
	// manifest itself proves that every frozen page passed before registration.
	var completed struct {
		Status string `json:"status"`
		Done   int    `json:"done"`
		Total  int    `json:"total"`
		Pages  []struct {
			Number  int      `json:"number"`
			Status  string   `json:"status"`
			Version int      `json:"version"`
			Checks  []string `json:"checks"`
		} `json:"pages"`
	}
	if json.Unmarshal(raw, &completed) != nil || completed.Status != "completed" || completed.Total < 1 || completed.Total > 256 ||
		completed.Done != completed.Total || len(completed.Pages) != completed.Total {
		return false
	}
	for index, page := range completed.Pages {
		if page.Number != index+1 || page.Status != "passed" || page.Version < 1 || len(page.Checks) == 0 {
			return false
		}
	}
	return true
}

func publicPageBookJSON(value any) bool {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			// The public PageBook contract has none of these fields. Reject them
			// recursively so callers cannot persist private storage metadata.
			switch strings.ToLower(key) {
			case "assets", "asset_root", "object_key", "source", "pdf":
				return false
			}
			if !publicPageBookJSON(child) {
				return false
			}
		}
	case []any:
		for _, child := range value {
			if !publicPageBookJSON(child) {
				return false
			}
		}
	}
	return true
}

func validPageBookObject(run AgentQueryRun, object AgentStoredObject) bool {
	if validateDocumentObject(object, run.UserID, true) != nil {
		return false
	}
	parts := agentDocumentObjectPattern.FindStringSubmatch(object.ObjectKey)
	return parts != nil && parts[2] == strconv.FormatInt(run.ConversationID, 10) && parts[3] == strconv.FormatInt(run.ID, 10)
}

// Ensure registers one already-stored PDF. A key is a server-derived
// idempotency identity. The terminal Run row is locked so registration cannot
// race ownership/status changes, while a second edition gets the next version.
func (m *AgentPageBookModel) Ensure(ctx context.Context, run AgentQueryRun, key, title string, pdf AgentStoredObject, manifest []byte) (*AgentPageBookEdition, error) {
	if !validPageBookLookup(m, ctx, run) || !agentRunDigestPattern.MatchString(key) || title == "" || len(title) > 255 || !utf8.ValidString(title) ||
		(run.Status != AgentRunStatusCompleted && run.Status != AgentRunStatusFailed) || !validPageBookObject(run, pdf) || !validPageBookManifest(manifest) {
		return nil, ErrAgentDocumentInvalid
	}
	tx, err := m.session().BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var owner, conversationID int64
	var taskNo, status string
	if err := tx.QueryRowContext(ctx, "SELECT user_id,conversation_id,task_no,status FROM agent_runs WHERE id=? FOR UPDATE", run.ID).
		Scan(&owner, &conversationID, &taskNo, &status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAgentDocumentNotFound
		}
		return nil, err
	}
	if owner != run.UserID || conversationID != run.ConversationID || taskNo != run.TaskNo {
		return nil, ErrAgentDocumentNotFound
	}
	if status != run.Status || status != AgentRunStatusCompleted && status != AgentRunStatusFailed {
		return nil, ErrAgentDocumentInvalid
	}
	if existing, err := scanAgentPageBook(tx.QueryRowContext(ctx, "SELECT "+agentPageBookColumns+" FROM agent_page_book_editions WHERE run_id=? AND edition_key=?", run.ID, key)); err == nil {
		if existing.Title != title || existing.PDF != pdf || string(existing.Manifest) != string(manifest) {
			return nil, ErrAgentDocumentConflict
		}
		return existing, nil
	} else if !errors.Is(err, ErrAgentDocumentNotFound) {
		return nil, err
	}
	var version int
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(version_no),0)+1 FROM agent_page_book_editions WHERE run_id=?", run.ID).Scan(&version); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO agent_page_book_editions
		(edition_key,conversation_id,run_id,user_id,version_no,title,object_key,object_size,object_sha256,manifest_json)
		VALUES(?,?,?,?,?,?,?,?,?,?)`, key, run.ConversationID, run.ID, run.UserID, version, title, pdf.ObjectKey, pdf.Size, pdf.SHA256, manifest); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return m.ByKey(ctx, run, key)
}

func (m *AgentPageBookModel) Latest(ctx context.Context, run AgentQueryRun) (*AgentPageBookEdition, error) {
	if !validPageBookLookup(m, ctx, run) {
		return nil, ErrAgentDocumentNotFound
	}
	return scanAgentPageBook(m.session().QueryRowContext(ctx, "SELECT "+agentPageBookColumns+" FROM agent_page_book_editions WHERE run_id=? AND user_id=? AND conversation_id=? ORDER BY version_no DESC LIMIT 1", run.ID, run.UserID, run.ConversationID))
}

func (m *AgentPageBookModel) ByKey(ctx context.Context, run AgentQueryRun, key string) (*AgentPageBookEdition, error) {
	if !validPageBookLookup(m, ctx, run) || !agentRunDigestPattern.MatchString(key) {
		return nil, ErrAgentDocumentNotFound
	}
	return scanAgentPageBook(m.session().QueryRowContext(ctx, "SELECT "+agentPageBookColumns+" FROM agent_page_book_editions WHERE run_id=? AND user_id=? AND conversation_id=? AND edition_key=?", run.ID, run.UserID, run.ConversationID, key))
}

func validPageBookLookup(m *AgentPageBookModel, ctx context.Context, run AgentQueryRun) bool {
	return m != nil && m.DB != nil && ctx != nil && (m.worker == nil || m.workerRun == run.ID) && run.ID > 0 && run.UserID > 0 && run.ConversationID > 0 && agentRunNoPattern.MatchString(run.TaskNo)
}

const agentPageBookColumns = `edition_key,title,object_key,object_size,object_sha256,manifest_json,version_no,user_id,conversation_id,run_id`

type agentPageBookScanner interface{ Scan(...any) error }

func scanAgentPageBook(row agentPageBookScanner) (*AgentPageBookEdition, error) {
	var out AgentPageBookEdition
	var userID, conversationID, runID int64
	out.PDF.MIMEType = "application/pdf"
	if err := row.Scan(&out.Key, &out.Title, &out.PDF.ObjectKey, &out.PDF.Size, &out.PDF.SHA256, &out.Manifest, &out.Version, &userID, &conversationID, &runID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAgentDocumentNotFound
		}
		return nil, err
	}
	parts := agentDocumentObjectPattern.FindStringSubmatch(out.PDF.ObjectKey)
	if !agentRunDigestPattern.MatchString(out.Key) || out.Title == "" || out.Version < 1 || !validPageBookManifest(out.Manifest) ||
		parts == nil || parts[1] != strconv.FormatInt(userID, 10) || parts[2] != strconv.FormatInt(conversationID, 10) || parts[3] != strconv.FormatInt(runID, 10) ||
		parts[4] != out.PDF.SHA256 || parts[5] != "pdf" || out.PDF.Size <= 0 || out.PDF.Size > AgentDocumentMaxPDFBytes {
		return nil, ErrAgentDocumentInvalid
	}
	return &out, nil
}
