package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	mysql "github.com/go-sql-driver/mysql"
)

var (
	ErrAgentTaskNotFound = errors.New("agent task state not found")
	ErrAgentTaskConflict = errors.New("agent task state changed by another writer")
	ErrAgentTaskInvalid  = errors.New("invalid agent task state")
)

// AgentTaskSectionMaxBytes bounds each JSON section of a task state.
const AgentTaskSectionMaxBytes = 64 << 10

// AgentTaskState is one conversation's task progress across runs. Sections are
// JSON documents whose shape the tools writing them define; Version is the
// database's write counter.
type AgentTaskState struct {
	Version  uint64          `json:"version"`
	Goal     json.RawMessage `json:"goal,omitempty"`
	Style    json.RawMessage `json:"style,omitempty"`
	Plan     json.RawMessage `json:"plan,omitempty"`
	Document json.RawMessage `json:"document,omitempty"`
	Counters json.RawMessage `json:"counters,omitempty"`
}

func validAgentTaskSection(raw []byte) bool {
	return len(raw) == 0 || len(raw) <= AgentTaskSectionMaxBytes && json.Valid(raw)
}

func (s *AgentTaskState) valid() bool {
	for _, section := range [][]byte{s.Goal, s.Style, s.Plan, s.Document, s.Counters} {
		if !validAgentTaskSection(section) {
			return false
		}
	}
	return true
}

// AgentTaskUpdate identifies the run writing on behalf of its conversation.
// The run must still hold a live lease.
type AgentTaskUpdate struct {
	RunID          int64
	UserID         int64
	ConversationID int64
	LeaseOwner     string
}

type AgentTaskModel struct{ DB *sql.DB }

func NewAgentTaskModel(db *sql.DB) *AgentTaskModel { return &AgentTaskModel{DB: db} }

const agentTaskColumns = `goal_json,style_json,plan_json,document_json,counters_json,version`

// Load returns the conversation's task state, nil when none was saved yet.
// Another user's conversation reads the same way, so existence never leaks.
func (m *AgentTaskModel) Load(ctx context.Context, userID, conversationID int64) (*AgentTaskState, error) {
	if m == nil || m.DB == nil || userID <= 0 || conversationID <= 0 {
		return nil, ErrAgentTaskInvalid
	}
	var sections [5]sql.NullString
	var state AgentTaskState
	err := m.DB.QueryRowContext(ctx, "SELECT "+agentTaskColumns+" FROM agent_tasks WHERE conversation_id=? AND user_id=?", conversationID, userID).
		Scan(&sections[0], &sections[1], &sections[2], &sections[3], &sections[4], &state.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	state.Goal, state.Style, state.Plan, state.Document, state.Counters = sectionBytes(sections[0]), sectionBytes(sections[1]), sectionBytes(sections[2]), sectionBytes(sections[3]), sectionBytes(sections[4])
	return &state, nil
}

func sectionBytes(section sql.NullString) json.RawMessage {
	if !section.Valid || section.String == "" {
		return nil
	}
	return json.RawMessage(section.String)
}

// Update applies mutate to the conversation's task state in one transaction,
// creating it on first use, and returns the saved state. The run must belong to
// the same user and conversation and still hold its lease. mutate sees the
// current state with its Version, so a writer holding a stale copy can refuse.
// It runs under row locks and must stay quick.
func (m *AgentTaskModel) Update(ctx context.Context, in AgentTaskUpdate, mutate func(*AgentTaskState) error) (*AgentTaskState, error) {
	// An empty lease owner is simply no lease; the row check reports it as lost.
	if m == nil || m.DB == nil || in.RunID <= 0 || in.UserID <= 0 || in.ConversationID <= 0 || mutate == nil {
		return nil, ErrAgentTaskInvalid
	}
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var owner, conversation uint64
	if err := tx.QueryRowContext(ctx, "SELECT user_id,conversation_id FROM agent_runs WHERE id=? FOR UPDATE", in.RunID).Scan(&owner, &conversation); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrAgentTaskNotFound
		}
		return nil, err
	}
	if int64(owner) != in.UserID || int64(conversation) != in.ConversationID {
		return nil, ErrAgentTaskNotFound
	}
	var fresh bool
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(lease_owner=? AND lease_until>CURRENT_TIMESTAMP(3),FALSE) FROM agent_runs WHERE id=?", in.LeaseOwner, in.RunID).Scan(&fresh); err != nil {
		return nil, err
	}
	if !fresh {
		return nil, ErrAgentRunLeaseLost
	}
	var sections [5]sql.NullString
	var state AgentTaskState
	err = tx.QueryRowContext(ctx, "SELECT "+agentTaskColumns+" FROM agent_tasks WHERE conversation_id=? AND user_id=? FOR UPDATE", in.ConversationID, in.UserID).
		Scan(&sections[0], &sections[1], &sections[2], &sections[3], &sections[4], &state.Version)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	state.Goal, state.Style, state.Plan, state.Document, state.Counters = sectionBytes(sections[0]), sectionBytes(sections[1]), sectionBytes(sections[2]), sectionBytes(sections[3]), sectionBytes(sections[4])
	if err := mutate(&state); err != nil {
		return nil, err
	}
	if !state.valid() {
		return nil, ErrAgentTaskInvalid
	}
	values := []any{sectionString(state.Goal), sectionString(state.Style), sectionString(state.Plan), sectionString(state.Document), sectionString(state.Counters)}
	if exists {
		result, err := tx.ExecContext(ctx, "UPDATE agent_tasks SET goal_json=?,style_json=?,plan_json=?,document_json=?,counters_json=?,version=version+1 WHERE conversation_id=? AND user_id=? AND version=?",
			values[0], values[1], values[2], values[3], values[4], in.ConversationID, in.UserID, state.Version)
		if err != nil {
			return nil, err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return nil, err
		}
		if affected != 1 {
			return nil, ErrAgentTaskConflict
		}
		state.Version++
	} else {
		if _, err := tx.ExecContext(ctx, "INSERT INTO agent_tasks(conversation_id,user_id,"+agentTaskColumns+") VALUES(?,?,?,?,?,?,?,?)",
			in.ConversationID, in.UserID, values[0], values[1], values[2], values[3], values[4], 1); err != nil {
			var duplicate *mysql.MySQLError
			if errors.As(err, &duplicate) && duplicate.Number == 1062 {
				return nil, ErrAgentTaskConflict
			}
			return nil, err
		}
		state.Version = 1
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &state, nil
}

func sectionString(section json.RawMessage) any {
	if len(section) == 0 {
		return nil
	}
	return string(section)
}
