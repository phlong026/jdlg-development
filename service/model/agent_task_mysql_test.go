package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// agentMigrationFileStatements reads a checked-in Agent migration as the
// production runner does: comments dropped, split on semicolons.
func agentMigrationFileStatements(t *testing.T, name string) []string {
	t.Helper()
	raw, err := os.ReadFile("../sql/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var lines, statements []string
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			lines = append(lines, line)
		}
	}
	for _, statement := range strings.Split(strings.Join(lines, "\n"), ";") {
		if strings.TrimSpace(statement) != "" {
			statements = append(statements, statement)
		}
	}
	return statements
}

// agentTaskTestDB is the Agent schema plus the task state migration.
func agentTaskTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db := agentAttachmentTestDB(t)
	if err := NewAITaskModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// PREPARE/EXECUTE must stay on one connection, as in production.
	for _, statement := range agentMigrationFileStatements(t, "agent_tools_v1_up.sql") {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestAgentTaskMySQLStateLifecycle(t *testing.T) {
	db := agentTaskTestDB(t)
	ctx := context.Background()
	runs := NewAgentRunModel(db)
	tasks := NewAgentTaskModel(db)
	record := agentRunFixtureCreate(t, runs, agentRunFixtureSpec(1))
	write := func(s *AgentTaskState) error { return nil }
	claim := AgentTaskUpdate{RunID: record.Run.ID, UserID: 1, ConversationID: record.Run.ConversationID}

	if state, err := tasks.Load(ctx, 1, record.Run.ConversationID); err != nil || state != nil {
		t.Fatalf("a new conversation must have no task state: %+v err=%v", state, err)
	}
	if state, err := tasks.Load(ctx, 2, record.Run.ConversationID); err != nil || state != nil {
		t.Fatalf("another user read the task state: %+v err=%v", state, err)
	}
	// Without a lease nothing can be written.
	if _, err := tasks.Update(ctx, claim, write); !errors.Is(err, ErrAgentRunLeaseLost) {
		t.Fatalf("write without a lease accepted: %v", err)
	}

	owner := "owner_" + strings.ReplaceAll(record.Run.TaskNo, "run_", "")
	if _, err := db.Exec("UPDATE agent_runs SET status='executing_tool',lease_owner=?,lease_until=CURRENT_TIMESTAMP(3)+INTERVAL 90 SECOND WHERE id=?", owner, record.Run.ID); err != nil {
		t.Fatal(err)
	}
	claim.LeaseOwner = owner
	state, err := tasks.Update(ctx, claim, func(s *AgentTaskState) error {
		s.Plan = json.RawMessage(`{"pages":["一层","二层"]}`)
		return nil
	})
	if err != nil || state.Version != 1 || string(state.Plan) != `{"pages":["一层","二层"]}` {
		t.Fatalf("first write: state=%+v err=%v", state, err)
	}
	loaded, err := tasks.Load(ctx, 1, record.Run.ConversationID)
	if err != nil || loaded.Version != 1 || string(loaded.Plan) != `{"pages":["一层","二层"]}` {
		t.Fatalf("saved task state did not read back: %+v err=%v", loaded, err)
	}
	// A later write advances the version and keeps the other sections.
	state, err = tasks.Update(ctx, claim, func(s *AgentTaskState) error {
		s.Counters = json.RawMessage(`{"rounds":2}`)
		return nil
	})
	if err != nil || state.Version != 2 || string(state.Plan) != `{"pages":["一层","二层"]}` || string(state.Counters) != `{"rounds":2}` {
		t.Fatalf("second write: state=%+v err=%v", state, err)
	}
	// A writer holding a stale copy is refused; nothing changes.
	_, err = tasks.Update(ctx, claim, func(s *AgentTaskState) error {
		if s.Version != 1 {
			return ErrAgentTaskConflict
		}
		s.Style = json.RawMessage(`{"name":"新宋式"}`)
		return nil
	})
	if !errors.Is(err, ErrAgentTaskConflict) {
		t.Fatalf("stale writer accepted: %v", err)
	}
	if loaded, _ = tasks.Load(ctx, 1, record.Run.ConversationID); loaded.Version != 2 || len(loaded.Style) != 0 {
		t.Fatalf("a refused write changed the task state: %+v", loaded)
	}
	// Each section must be bounded, valid JSON.
	for name, section := range map[string]json.RawMessage{
		"broken":       json.RawMessage(`{"goal":`),
		"broken_array": json.RawMessage(`[1,2,3`),
		"oversized":    json.RawMessage(`{"goal":"` + strings.Repeat("甲", AgentTaskSectionMaxBytes) + `"}`),
	} {
		if _, err := tasks.Update(ctx, claim, func(s *AgentTaskState) error { s.Goal = section; return nil }); !errors.Is(err, ErrAgentTaskInvalid) {
			t.Fatalf("%s section accepted: %v", name, err)
		}
	}
	// Ownership: another user or conversation cannot write through this run.
	for name, other := range map[string]AgentTaskUpdate{
		"other_user":         {RunID: record.Run.ID, UserID: 2, ConversationID: claim.ConversationID, LeaseOwner: owner},
		"other_conversation": {RunID: record.Run.ID, UserID: 1, ConversationID: claim.ConversationID + 1, LeaseOwner: owner},
	} {
		if _, err := tasks.Update(ctx, other, func(s *AgentTaskState) error { s.Goal = json.RawMessage(`{}`); return nil }); !errors.Is(err, ErrAgentTaskNotFound) {
			t.Fatalf("%s wrote the task state: %v", name, err)
		}
	}
	// The lease must be the live one.
	for name, lease := range map[string]string{"other_owner": "someone_else", "expired": owner} {
		if name == "expired" {
			if _, err := db.Exec("UPDATE agent_runs SET lease_until=CURRENT_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE id=?", record.Run.ID); err != nil {
				t.Fatal(err)
			}
		}
		stale := claim
		stale.LeaseOwner = lease
		if _, err := tasks.Update(ctx, stale, func(s *AgentTaskState) error { s.Goal = json.RawMessage(`{}`); return nil }); !errors.Is(err, ErrAgentRunLeaseLost) {
			t.Fatalf("%s lease wrote the task state: %v", name, err)
		}
	}
	if loaded, _ = tasks.Load(ctx, 1, record.Run.ConversationID); loaded.Version != 2 || len(loaded.Goal) != 0 {
		t.Fatalf("a refused write changed the task state: %+v", loaded)
	}
}
