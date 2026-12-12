package model

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestAgentRunMySQLIntentAtomicCheckpointAndTerminalProjection(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	runs := NewAgentRunModel(db)
	run := agentRunFixtureCreate(t, runs, agentRunFixtureSpec(1))
	claim := agentRunFixtureClaim(t, runs)
	agentRunFixtureCheckpoint(t, runs, claim, AgentRunCheckpoint{Status: AgentRunStatusValidating})
	before := agentRunFixtureCheckpoint(t, runs, claim, AgentRunCheckpoint{Status: AgentRunStatusPreparingFiles, Stage: "read_files"})
	queries := NewAgentQueryModel(db)
	legacy, err := queries.OwnedRunSnapshot(ctx, 1, run.Run.TaskNo)
	if err != nil || legacy.Run.DesignBriefJSON != "" {
		t.Fatalf("legacy empty intent snapshot: %v", err)
	}
	intent := checkpointIntentFixture()
	cp := AgentRunCheckpoint{Status: AgentRunStatusUnderstanding, Stage: "understand_requirements", Intent: &intent,
		ContextCiphertext: "intent-and-private-state", MessageDelta: "已确认只分析需求。"}
	beforeEvents := agentRunTestCount(t, db, "agent_run_events")
	agentQueryExec(t, db, "CREATE TRIGGER reject_agent_intent_event BEFORE INSERT ON agent_run_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture intent event failure'")
	if _, err := runs.Checkpoint(ctx, run.Run.ID, claim.Run.LeaseOwner, cp); err == nil {
		t.Fatal("intent checkpoint committed despite rejected event")
	}
	after, err := runs.Find(ctx, 1, run.Run.TaskNo)
	if err != nil || after.Run.DesignBriefJSON != "" || after.Run.Status != before.Run.Status || after.Run.ContextCiphertext != before.Run.ContextCiphertext ||
		agentRunTestCount(t, db, "agent_run_events") != beforeEvents {
		t.Fatalf("intent, status or private state escaped rollback: %v", err)
	}
	var visible string
	if err := db.QueryRow("SELECT content_text FROM agent_messages WHERE run_id=? AND role='assistant'", run.Run.ID).Scan(&visible); err != nil || visible != "" {
		t.Fatalf("visible text escaped rollback: %v", err)
	}
	agentQueryExec(t, db, "DROP TRIGGER reject_agent_intent_event")
	agentQueryExec(t, db, "UPDATE agent_runs SET lease_until=CURRENT_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE id=?", run.Run.ID)
	if _, err := runs.Checkpoint(ctx, run.Run.ID, claim.Run.LeaseOwner, cp); !errors.Is(err, ErrAgentRunLeaseLost) {
		t.Fatalf("expired worker persisted intent: %v", err)
	}
	claim = agentRunFixtureClaim(t, runs)
	persisted := agentRunFixtureCheckpoint(t, runs, claim, cp)
	parsed, err := ParseAgentIntentRecord(persisted.Run.DesignBriefJSON)
	if err != nil || !reflect.DeepEqual(parsed, &intent) {
		t.Fatalf("validated intent not persisted: %v", err)
	}
	// Equivalent whitespace is not a plan change; different validated content is.
	formatted, _ := json.MarshalIndent(intent, "", " ")
	agentQueryExec(t, db, "UPDATE agent_runs SET design_brief_json=? WHERE id=?", string(formatted), run.Run.ID)
	agentRunFixtureCheckpoint(t, runs, claim, AgentRunCheckpoint{Status: AgentRunStatusUnderstanding, Stage: "understand_requirements", Intent: &intent})
	changed := intent
	changed.Message = "替换已冻结的计划"
	beforeEvents = agentRunTestCount(t, db, "agent_run_events")
	if _, err := runs.Checkpoint(ctx, run.Run.ID, claim.Run.LeaseOwner, AgentRunCheckpoint{Status: AgentRunStatusFinalizing, Stage: "finalize_result", Intent: &changed,
		ContextCiphertext: "must-not-replace-state", MessageDelta: "不得泄漏的新文字"}); !errors.Is(err, ErrAgentRunConflict) {
		t.Fatalf("a different intent replaced the frozen plan: %v", err)
	}
	after, err = runs.Find(ctx, 1, run.Run.TaskNo)
	if err != nil || after.Run.DesignBriefJSON != persisted.Run.DesignBriefJSON || after.Run.ContextCiphertext != persisted.Run.ContextCiphertext || after.Run.Status != AgentRunStatusUnderstanding ||
		agentRunTestCount(t, db, "agent_run_events") != beforeEvents {
		t.Fatalf("rejected replacement altered the checkpoint: %v", err)
	}
	// A later checkpoint without Intent must not erase the confirmed record.
	agentRunFixtureCheckpoint(t, runs, claim, AgentRunCheckpoint{Status: AgentRunStatusFinalizing, Stage: "finalize_result"})
	completed := agentRunFixtureCheckpoint(t, runs, claim, AgentRunCheckpoint{Status: AgentRunStatusCompleted, Stage: "finalize_result"})
	if completed.Run.ContextCiphertext != "" || completed.Run.DesignBriefJSON != persisted.Run.DesignBriefJSON {
		t.Fatal("terminal cleanup lost intent or retained private execution state")
	}
	snapshot, err := queries.OwnedRunSnapshot(ctx, 1, run.Run.TaskNo)
	if err != nil || snapshot.Run.DesignBriefJSON != persisted.Run.DesignBriefJSON || agentQueryAssistant(t, snapshot.Messages, run.Run.TaskNo) != cp.MessageDelta {
		t.Fatalf("terminal intent snapshot: %v", err)
	}
	history, err := queries.OwnedConversationDetail(ctx, 1, run.ConversationNo, "", 3)
	if err != nil || len(history.Runs) != 1 || history.Runs[0].DesignBriefJSON != persisted.Run.DesignBriefJSON {
		t.Fatalf("history omitted intent: %v", err)
	}
	if _, err := queries.OwnedRunSnapshot(ctx, 2, run.Run.TaskNo); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatalf("foreign user read intent: %v", err)
	}
}

func TestAgentRunMySQLArchivesOnlyTerminalDesignReceipt(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	runs := NewAgentRunModel(db)
	run := agentRunFixtureCreate(t, runs, agentRunFixtureSpec(1))
	claim := agentRunFixtureClaim(t, runs)
	raw := json.RawMessage(`{"design_version":1,"quote":{"unit":5},"items":[{"id":"D1P1"}]}`)
	if _, err := runs.Checkpoint(ctx, run.Run.ID, claim.Run.LeaseOwner, AgentRunCheckpoint{Status: AgentRunStatusValidating, DesignReceipt: raw}); !errors.Is(err, ErrAgentRunInvalid) {
		t.Fatalf("nonterminal receipt: %v", err)
	}
	for _, status := range []string{AgentRunStatusValidating, AgentRunStatusPreparingFiles, AgentRunStatusUnderstanding, AgentRunStatusFinalizing} {
		agentRunFixtureCheckpoint(t, runs, claim, AgentRunCheckpoint{Status: status})
	}
	agentRunFixtureCheckpoint(t, runs, claim, AgentRunCheckpoint{Status: AgentRunStatusCompleted, DesignReceipt: raw, MessageDelta: "已报价"})
	var saved, text string
	if err := db.QueryRow("SELECT content_json,content_text FROM agent_messages WHERE run_id=? AND role='assistant'", run.Run.ID).Scan(&saved, &text); err != nil || saved != string(raw) || text != "已报价" {
		t.Fatalf("receipt=%q text=%q err=%v", saved, text, err)
	}
}

func TestAgentRunMySQLIntentPreservesLegacyBriefUntilValidated(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	runs := NewAgentRunModel(db)
	run := agentRunFixtureCreate(t, runs, agentRunFixtureSpec(1))
	legacy := `{"building_type":"villa","old_summary":"保留旧摘要"}`
	agentQueryExec(t, db, "UPDATE agent_runs SET design_brief_json=? WHERE id=?", legacy, run.Run.ID)
	claim := agentRunFixtureClaim(t, runs)
	preserved := agentRunFixtureCheckpoint(t, runs, claim, AgentRunCheckpoint{Status: AgentRunStatusValidating})
	if preserved.Run.DesignBriefJSON != legacy {
		t.Fatal("checkpoint without intent erased a legacy design brief")
	}
	invalid := checkpointIntentFixture()
	invalid.Version = 99
	if _, err := runs.Checkpoint(ctx, run.Run.ID, claim.Run.LeaseOwner, AgentRunCheckpoint{Status: AgentRunStatusPreparingFiles, Intent: &invalid}); !errors.Is(err, ErrAgentRunInvalid) {
		t.Fatalf("invalid intent replaced legacy data: %v", err)
	}
	after, err := runs.Find(ctx, 1, run.Run.TaskNo)
	if err != nil || after.Run.DesignBriefJSON != legacy || after.Run.Status != AgentRunStatusValidating {
		t.Fatalf("invalid intent changed legacy checkpoint: %v", err)
	}
	intent := checkpointIntentFixture()
	persisted := agentRunFixtureCheckpoint(t, runs, claim, AgentRunCheckpoint{Status: AgentRunStatusPreparingFiles, Intent: &intent})
	parsed, err := ParseAgentIntentRecord(persisted.Run.DesignBriefJSON)
	if err != nil || !reflect.DeepEqual(parsed, &intent) {
		t.Fatalf("legacy brief prevented the first validated intent: %v", err)
	}
}

func TestAgentQueryMySQLIntentByteLimitAndLegacyRows(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	run := agentQueryFixtureRun(t, db, 1, "")
	queries := NewAgentQueryModel(db)
	valid := checkpointIntentFixture()
	encoded, err := agentRunIntentJSON(&valid)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		raw  any
		want string
	}{
		{name: "null"},
		{name: "empty", raw: ""},
		{name: "validated", raw: encoded, want: encoded},
		{name: "legacy_brief", raw: `{"legacy":"private design notes"}`, want: `{"legacy":"private design notes"}`},
		{name: "oversized_ascii", raw: strings.Repeat("x", AgentIntentMaxBytes+1)},
		{name: "oversized_utf8_bytes", raw: strings.Repeat("界", AgentIntentMaxBytes/3+1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			agentQueryExec(t, db, "UPDATE agent_runs SET design_brief_json=? WHERE id=?", test.raw, run.Run.ID)
			snapshot, err := queries.OwnedRunSnapshot(ctx, 1, run.Run.TaskNo)
			if err != nil || snapshot.Run.DesignBriefJSON != test.want {
				t.Fatalf("bounded internal projection differs: %v", err)
			}
		})
	}
}
