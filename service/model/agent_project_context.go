package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

var (
	ErrAgentProjectContextNotFound = errors.New("agent project context not found")
	ErrAgentProjectContextInvalid  = errors.New("agent project context invalid")
	ErrAgentProjectContextConflict = errors.New("agent project context conflicts with existing binding")
)

// AgentProjectContext is the server-owned snapshot the user explicitly bound
// to one Agent conversation. It never accepts a project snapshot from a tool.
type AgentProjectContext struct {
	ConversationNo string          `json:"conversation_id"`
	ProjectID      string          `json:"project_id"`
	Project        json.RawMessage `json:"project"`
	Notes          json.RawMessage `json:"notes"`
	Source         string          `json:"source"`
	BoundAt        time.Time       `json:"bound_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

type AgentProjectPreference struct {
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value"`
	Source    string          `json:"source"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

type AgentProjectContextModel struct{ DB *sql.DB }

func NewAgentProjectContextModel(db *sql.DB) *AgentProjectContextModel {
	return &AgentProjectContextModel{DB: db}
}

func validAgentProjectContextJSON(raw json.RawMessage, limit int) bool {
	return len(raw) > 0 && len(raw) <= limit && json.Valid(raw)
}

func agentProjectContextSchemaMissing(err error) bool {
	var mysqlErr *mysql.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1146
}

// Bind verifies the conversation belongs to the caller inside the same write
// transaction. A conversation may be bound once: retrying its current project
// is idempotent, while switching it to another project is rejected.
func (m *AgentProjectContextModel) Bind(ctx context.Context, userID int64, conversationNo, projectID string, project, notes json.RawMessage, source string) (*AgentProjectContext, error) {
	if m == nil || m.DB == nil || userID <= 0 || !agentConversationNo.MatchString(conversationNo) || strings.TrimSpace(projectID) == "" || len(projectID) > 128 ||
		!validAgentProjectContextJSON(project, 16<<10) || !validAgentProjectContextJSON(notes, 48<<10) || source != "project_notes" {
		return nil, ErrAgentProjectContextInvalid
	}
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var conversationID int64
	if err = tx.QueryRowContext(ctx, "SELECT id FROM agent_conversations WHERE conversation_no=? AND user_id=? FOR UPDATE", conversationNo, userID).Scan(&conversationID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAgentProjectContextNotFound
		}
		return nil, err
	}
	var existingProjectID string
	err = tx.QueryRowContext(ctx, "SELECT project_id FROM agent_project_contexts WHERE conversation_id=? AND user_id=? FOR UPDATE", conversationID, userID).Scan(&existingProjectID)
	if err == nil {
		if existingProjectID != projectID {
			return nil, ErrAgentProjectContextConflict
		}
		if err = tx.Commit(); err != nil {
			return nil, err
		}
		return m.Get(ctx, userID, conversationNo)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO agent_project_contexts(conversation_id,user_id,project_id,project_json,notes_json,source,bound_at)
		VALUES(?,?,?,?,?,?,CURRENT_TIMESTAMP(3))`, conversationID, userID, projectID, string(project), string(notes), source); err != nil {
		return nil, agentProjectContextWriteError(err)
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return m.Get(ctx, userID, conversationNo)
}

func agentProjectContextWriteError(err error) error {
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
		return ErrAgentProjectContextConflict
	}
	return err
}

func (m *AgentProjectContextModel) Get(ctx context.Context, userID int64, conversationNo string) (*AgentProjectContext, error) {
	if m == nil || m.DB == nil || userID <= 0 || !agentConversationNo.MatchString(conversationNo) {
		return nil, ErrAgentProjectContextInvalid
	}
	out := &AgentProjectContext{ConversationNo: conversationNo}
	err := m.DB.QueryRowContext(ctx, `SELECT p.project_id,p.project_json,p.notes_json,p.source,p.bound_at,p.updated_at
		FROM agent_project_contexts p JOIN agent_conversations c ON c.id=p.conversation_id AND c.user_id=p.user_id
		WHERE p.user_id=? AND c.conversation_no=?`, userID, conversationNo).Scan(&out.ProjectID, &out.Project, &out.Notes, &out.Source, &out.BoundAt, &out.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) || agentProjectContextSchemaMissing(err) {
		return nil, ErrAgentProjectContextNotFound
	}
	if err != nil {
		return nil, err
	}
	if out.Source != "project_notes" || !validAgentProjectContextJSON(out.Project, 16<<10) || !validAgentProjectContextJSON(out.Notes, 48<<10) {
		return nil, ErrAgentProjectContextInvalid
	}
	return out, nil
}

// GetByConversationID is for the run worker, which holds only the internal
// conversation id in its lease claim. Ownership remains part of the query.
func (m *AgentProjectContextModel) GetByConversationID(ctx context.Context, userID, conversationID int64) (*AgentProjectContext, error) {
	if m == nil || m.DB == nil || userID <= 0 || conversationID <= 0 {
		return nil, ErrAgentProjectContextInvalid
	}
	out := &AgentProjectContext{}
	err := m.DB.QueryRowContext(ctx, `SELECT c.conversation_no,p.project_id,p.project_json,p.notes_json,p.source,p.bound_at,p.updated_at
		FROM agent_project_contexts p JOIN agent_conversations c ON c.id=p.conversation_id AND c.user_id=p.user_id
		WHERE p.user_id=? AND p.conversation_id=?`, userID, conversationID).Scan(&out.ConversationNo, &out.ProjectID, &out.Project, &out.Notes, &out.Source, &out.BoundAt, &out.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) || agentProjectContextSchemaMissing(err) {
		return nil, ErrAgentProjectContextNotFound
	}
	if err != nil {
		return nil, err
	}
	if !agentConversationNo.MatchString(out.ConversationNo) || out.Source != "project_notes" || !validAgentProjectContextJSON(out.Project, 16<<10) || !validAgentProjectContextJSON(out.Notes, 48<<10) {
		return nil, ErrAgentProjectContextInvalid
	}
	return out, nil
}

func (m *AgentProjectContextModel) PutPreference(ctx context.Context, userID int64, projectID, key string, value json.RawMessage, source string) (*AgentProjectPreference, error) {
	if m == nil || m.DB == nil || userID <= 0 || strings.TrimSpace(projectID) == "" || len(projectID) > 128 || !agentProjectPreferenceKey.MatchString(key) || !validAgentProjectContextJSON(value, 8<<10) || source != "user" {
		return nil, ErrAgentProjectContextInvalid
	}
	_, err := m.DB.ExecContext(ctx, `INSERT INTO agent_project_preferences(user_id,project_id,preference_key,value_json,source)
		VALUES(?,?,?,?,?) ON DUPLICATE KEY UPDATE value_json=VALUES(value_json),source=VALUES(source),deleted_at=NULL,updated_at=CURRENT_TIMESTAMP(3)`, userID, projectID, key, string(value), source)
	if err != nil {
		return nil, err
	}
	return m.Preference(ctx, userID, projectID, key)
}

func (m *AgentProjectContextModel) Preference(ctx context.Context, userID int64, projectID, key string) (*AgentProjectPreference, error) {
	if m == nil || m.DB == nil || userID <= 0 || strings.TrimSpace(projectID) == "" || !agentProjectPreferenceKey.MatchString(key) {
		return nil, ErrAgentProjectContextInvalid
	}
	out := &AgentProjectPreference{Key: key}
	err := m.DB.QueryRowContext(ctx, `SELECT value_json,source,created_at,updated_at FROM agent_project_preferences
		WHERE user_id=? AND project_id=? AND preference_key=? AND deleted_at IS NULL`, userID, projectID, key).Scan(&out.Value, &out.Source, &out.CreatedAt, &out.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) || agentProjectContextSchemaMissing(err) {
		return nil, ErrAgentProjectContextNotFound
	}
	if err != nil {
		return nil, err
	}
	if out.Source != "user" || !validAgentProjectContextJSON(out.Value, 8<<10) {
		return nil, ErrAgentProjectContextInvalid
	}
	return out, nil
}

func (m *AgentProjectContextModel) Preferences(ctx context.Context, userID int64, projectID string) ([]AgentProjectPreference, error) {
	if m == nil || m.DB == nil || userID <= 0 || strings.TrimSpace(projectID) == "" {
		return nil, ErrAgentProjectContextInvalid
	}
	rows, err := m.DB.QueryContext(ctx, `SELECT preference_key,value_json,source,created_at,updated_at FROM agent_project_preferences
		WHERE user_id=? AND project_id=? AND deleted_at IS NULL ORDER BY preference_key LIMIT 32`, userID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AgentProjectPreference{}
	for rows.Next() {
		var item AgentProjectPreference
		if err = rows.Scan(&item.Key, &item.Value, &item.Source, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		if item.Source != "user" || !agentProjectPreferenceKey.MatchString(item.Key) || !validAgentProjectContextJSON(item.Value, 8<<10) {
			return nil, ErrAgentProjectContextInvalid
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (m *AgentProjectContextModel) DeletePreference(ctx context.Context, userID int64, projectID, key string) error {
	if m == nil || m.DB == nil || userID <= 0 || strings.TrimSpace(projectID) == "" || !agentProjectPreferenceKey.MatchString(key) {
		return ErrAgentProjectContextInvalid
	}
	result, err := m.DB.ExecContext(ctx, `UPDATE agent_project_preferences SET deleted_at=CURRENT_TIMESTAMP(3),updated_at=CURRENT_TIMESTAMP(3)
		WHERE user_id=? AND project_id=? AND preference_key=? AND deleted_at IS NULL`, userID, projectID, key)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrAgentProjectContextNotFound
	}
	return nil
}
