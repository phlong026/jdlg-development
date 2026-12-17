package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func agentDrawReferenceFixture(t *testing.T, db *sql.DB) (AIDrawAgentGuard, *AIDrawTask, []*AgentAttachmentRecord) {
	t.Helper()
	ctx := context.Background()
	attachments := []*AgentAttachmentRecord{}
	m := NewAgentAttachmentModel(db)
	for i := 0; i < 3; i++ {
		a := agentAttachmentFixture(1, 100)
		if i < 2 {
			a.FileKind, a.MIMEType, a.FileName = "image", "image/png", "参考图.png"
			a.ObjectKey = strings.TrimSuffix(a.ObjectKey, ".pdf") + ".png"
		}
		if err := m.Reserve(ctx, 1, "", a, 10000); err != nil {
			t.Fatal(err)
		}
		if err := m.MarkReady(ctx, 1, a.AttachmentNo); err != nil {
			t.Fatal(err)
		}
		attachments = append(attachments, a)
	}
	spec := agentRunFixtureSpec(1)
	for _, a := range attachments {
		spec.Request.AttachmentIDs = append(spec.Request.AttachmentIDs, a.AttachmentNo)
	}
	r := agentRunFixtureCreate(t, NewAgentRunModel(db), spec)
	owner := strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := db.Exec("UPDATE agent_runs SET status='executing_tool',lease_owner=?,lease_until=CURRENT_TIMESTAMP(3)+INTERVAL 90 SECOND WHERE id=?", owner, r.Run.ID); err != nil {
		t.Fatal(err)
	}
	agentDrawFixtureConsent(t, db, r.Run.ID, nil)
	g := AIDrawAgentGuard{RunID: r.Run.ID, ConversationID: r.Run.ConversationID, LeaseOwner: owner, AttachmentIDs: []string{attachments[1].AttachmentNo, attachments[0].AttachmentNo}}
	g = agentDrawFixtureStep(t, db, g, 1)
	task := agentDrawFixtureCreate(t, NewAIDrawStore(db), g, 1)
	if _, err := NewAITaskModel(db).ClaimPendingTasks(10); err != nil {
		t.Fatal(err)
	}
	return g, task, attachments
}

func TestAgentDrawReferencesMySQLOwnedOriginalImageSubsetAndOrder(t *testing.T) {
	db := agentDrawTestDB(t, true)
	g, task, _ := agentDrawReferenceFixture(t, db)
	ctx := context.Background()
	m := NewAgentDrawReferenceModel(db)
	before := agentDrawBalance(t, db, 1)
	plan, err := m.OwnedPlan(ctx, 1, task.TaskNo)
	if err != nil || plan.UserID != 1 || plan.RunID != g.RunID || plan.ConversationID != g.ConversationID || len(plan.AttachmentIDs) != 2 || plan.AttachmentIDs[0] != g.AttachmentIDs[0] || plan.AttachmentIDs[1] != g.AttachmentIDs[1] || plan.SourceArtifactID != "" {
		t.Fatalf("owned reference plan: %+v %v", plan, err)
	}
	if _, err := m.OwnedPlan(ctx, 2, task.TaskNo); !errors.Is(err, ErrAIDrawNotFound) {
		t.Fatalf("foreign child plan disclosed: %v", err)
	}
	if _, err := NewAIDrawStore(db).BeginDispatch(ctx, task.TaskNo); err != nil {
		t.Fatal(err)
	}
	if _, err := m.OwnedPlan(ctx, 1, task.TaskNo); err != nil {
		t.Fatalf("sent current child cannot resolve references: %v", err)
	}
	if agentDrawBalance(t, db, 1) != before || agentDrawCount(t, db, "stone_records") != 1 {
		t.Fatal("read-only plan changed billing")
	}
}

func TestAgentDrawReferencesMySQLRejectsTamperedOwnershipKindsAndBindings(t *testing.T) {
	db := agentDrawTestDB(t, true)
	g, task, attachments := agentDrawReferenceFixture(t, db)
	ctx := context.Background()
	m := NewAgentDrawReferenceModel(db)
	for _, test := range []struct {
		name   string
		change string
		revert string
	}{
		{"owner", "user_id=2", "user_id=1"},
		{"conversation", "conversation_id=999999", "conversation_id=" + int64String(g.ConversationID)},
		{"kind", "file_kind='pdf'", "file_kind='image'"},
		{"state", "parse_status='deleting'", "parse_status='ready'"},
		{"deleted", "deleted_at=CURRENT_TIMESTAMP(3)", "deleted_at=NULL"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := db.Exec("UPDATE agent_attachments SET "+test.change+" WHERE id=?", attachments[1].ID); err != nil {
				t.Fatal(err)
			}
			if _, err := m.OwnedPlan(ctx, 1, task.TaskNo); !errors.Is(err, ErrAIDrawNotFound) {
				t.Fatalf("unsafe reference accepted: %v", err)
			}
			if _, err := db.Exec("UPDATE agent_attachments SET "+test.revert+" WHERE id=?", attachments[1].ID); err != nil {
				t.Fatal(err)
			}
		})
	}
	if _, err := db.Exec("UPDATE agent_run_steps SET child_task_no='' WHERE tool_call_id=?", g.ExecutionID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.OwnedPlan(ctx, 1, task.TaskNo); !errors.Is(err, ErrAIDrawNotFound) {
		t.Fatalf("unlinked child resolved: %v", err)
	}
	if _, err := db.Exec("UPDATE agent_run_steps SET child_task_no=? WHERE tool_call_id=?", task.TaskNo, g.ExecutionID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE ai_tasks SET agent_dispatch_state='uncertain' WHERE id=?", task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.OwnedPlan(ctx, 1, task.TaskNo); !errors.Is(err, ErrAIDrawNotFound) {
		t.Fatalf("uncertain task prepared for resend: %v", err)
	}
}

func int64String(value int64) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func TestAgentDrawReferencesMySQLRejectsReferencesOutsideOriginalRequest(t *testing.T) {
	db := agentDrawTestDB(t, true)
	g, task, attachments := agentDrawReferenceFixture(t, db)
	ctx := context.Background()
	m := NewAgentDrawReferenceModel(db)
	var originalPayload string
	if err := db.QueryRow("SELECT request_payload FROM ai_tasks WHERE id=?", task.ID).Scan(&originalPayload); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(map[string]json.RawMessage){
		"not_original": func(fields map[string]json.RawMessage) {
			fields["agent_reference_attachment_ids"] = json.RawMessage(`["att_ffffffffffffffffffffffffffffffff"]`)
		},
		"duplicate": func(fields map[string]json.RawMessage) {
			fields["agent_reference_attachment_ids"], _ = json.Marshal([]string{g.AttachmentIDs[0], g.AttachmentIDs[0]})
		},
		"changed_source": func(fields map[string]json.RawMessage) {
			fields["agent_source_artifact_id"] = json.RawMessage(`"art_ffffffffffffffffffffffffffffffff"`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(originalPayload), &fields); err != nil {
				t.Fatal(err)
			}
			mutate(fields)
			raw, _ := json.Marshal(fields)
			if _, err := db.Exec("UPDATE ai_tasks SET request_payload=? WHERE id=?", string(raw), task.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := m.OwnedPlan(ctx, 1, task.TaskNo); !errors.Is(err, ErrAIDrawInvalid) {
				t.Fatalf("outside-original reference accepted: %v", err)
			}
		})
	}
	if _, err := db.Exec("UPDATE ai_tasks SET request_payload=? WHERE id=?", originalPayload, task.ID); err != nil {
		t.Fatal(err)
	}
	// PDF is a valid Responses input but cannot be passed as an image to draw.
	// Admission rejects it before creating/debiting a new child.
	pdfGuard := agentDrawFixtureStep(t, db, g, 2)
	pdfGuard.AttachmentIDs = []string{attachments[2].AttachmentNo}
	_, err := NewAIDrawStore(db).Create(ctx, agentDrawFixtureInput(pdfGuard), agentDrawFreeze(1))
	if !errors.Is(err, ErrAIDrawNotFound) || agentDrawBalance(t, db, 1) != 980 || agentDrawCount(t, db, "ai_tasks") != 1 || agentDrawCount(t, db, "stone_records") != 1 {
		t.Fatalf("non-image reference charged before rejection: %v", err)
	}
}
