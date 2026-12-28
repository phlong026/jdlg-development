package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

func TestAgentQueryMySQLDesignProgressFrozenAtRun(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	repo := NewAgentQueryModel(db)
	guard := agentDrawFixtureGuard(t, db, 1)
	child := agentArtifactFixtureSuccess(t, db, guard, 2)
	prior, err := NewAgentArtifactModel(db).EnsureFromChild(ctx, agentArtifactFixtureInput(guard, child))
	if err != nil || len(prior) != 2 {
		t.Fatalf("setup failure %v", err)
	}
	agentRunFixtureComplete(t, db, guard.RunID)
	var conv string
	if err := db.QueryRow("SELECT conversation_no FROM agent_conversations WHERE id=?", guard.ConversationID).Scan(&conv); err != nil {
		t.Fatal(err)
	}
	spec := agentRunFixtureSpec(1)
	spec.Request.RequestedConversationNo = conv
	run := agentRunFixtureCreate(t, NewAgentRunModel(db), spec)
	intent := AgentIntentRecord{Version: 1, Decision: "execute", Plan: AgentIntentPlan{Domain: "architecture", Action: "generate", Workflow: "design_document", Scope: "all", ExpectedOutput: "pdf"}}
	raw, err := json.Marshal(intent)
	if err != nil || ValidateAgentIntentRecord(intent) != nil {
		t.Fatal("invalid fixture")
	}
	agentQueryExec(t, db, "UPDATE agent_runs SET design_brief_json=? WHERE id=?", string(raw), run.Run.ID)
	agentQueryExec(t, db, agentMigrationFileStatements(t, "agent_tools_v1_up.sql")[0])
	body := fmt.Sprintf(`{"design_version":%d,"last_run":%d,"items":[{"artifact_id":%q},{"artifact_id":%q}]}`, guard.RunID, run.Run.ID, prior[0].Artifact.ArtifactNo, prior[1].Artifact.ArtifactNo)
	agentQueryExec(t, db, "INSERT INTO agent_tasks (user_id,conversation_id,goal_json) VALUES (1,?,?)", guard.ConversationID, body)
	check := func(want int) {
		t.Helper()
		got, err := repo.OwnedRunSnapshot(ctx, 1, run.Run.TaskNo)
		if err != nil || len(got.DesignArtifacts) != want || want > 0 && string(got.DesignGoal) != body || len(got.Artifacts) != 0 {
			t.Fatalf("wanted %d separately verified earlier artifacts, error %v", want, err)
		}
	}
	check(2)
	// An early cancellation may end before endDesignTurn saves a receipt.
	// Keep the latest items, but only while this exact goal still belongs to it.
	agentQueryExec(t, db, "UPDATE agent_runs SET status='cancelled' WHERE id=?", run.Run.ID)
	check(2)
	if _, err := repo.OwnedRunSnapshot(ctx, 2, run.Run.TaskNo); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatal("foreign owner")
	}
	agentQueryExec(t, db, "UPDATE agent_tasks SET goal_json=? WHERE conversation_id=?", fmt.Sprintf(`{"design_version":1,"last_run":%d,"items":[{"artifact_id":%q}]}`, guard.RunID, prior[0].Artifact.ArtifactNo), guard.ConversationID)
	check(0)
	agentRunFixtureComplete(t, db, run.Run.ID)
	agentQueryExec(t, db, "UPDATE agent_messages SET content_json=? WHERE run_id=? AND role='assistant'", body, run.Run.ID)
	check(2)
	// A superseding review is a complete snapshot. An omitted artifact field
	// cannot inherit an image from the same index in the frozen receipt.
	frozen := body
	partial := fmt.Sprintf(`{"design_version":%d,"last_run":%d,"items":[{"artifact_id":%q},{}]}`, guard.RunID, run.Run.ID, prior[0].Artifact.ArtifactNo)
	body = fmt.Sprintf(`{"design_version":%d,"last_run":%d,"plan_edited_run":%d,"items":[{},{"artifact_id":%q}]}`, guard.RunID, run.Run.ID, run.Run.ID, prior[1].Artifact.ArtifactNo)
	agentQueryExec(t, db, "UPDATE agent_messages SET content_json=? WHERE run_id=? AND role='assistant'", partial, run.Run.ID)
	agentQueryExec(t, db, "UPDATE agent_tasks SET goal_json=? WHERE conversation_id=?", body, guard.ConversationID)
	check(1)
	body = frozen
	agentQueryExec(t, db, "UPDATE agent_messages SET content_json=? WHERE run_id=? AND role='assistant'", body, run.Run.ID)
	agentQueryExec(t, db, "UPDATE agent_artifacts SET user_id=2 WHERE artifact_no=?", prior[0].Artifact.ArtifactNo)
	check(1)
	agentQueryExec(t, db, "UPDATE ai_tasks SET status='failed' WHERE task_no=?", child.TaskNo)
	check(0)
	agentQueryExec(t, db, "UPDATE ai_tasks SET status='success',result_payload='{}' WHERE task_no=?", child.TaskNo)
	check(0)
	agentQueryExec(t, db, "UPDATE agent_runs SET design_brief_json=NULL WHERE id=?", run.Run.ID)
	got, err := repo.OwnedRunSnapshot(ctx, 1, run.Run.TaskNo)
	if err != nil || len(got.DesignGoal) != 0 {
		t.Fatal("unclassified run inherited conversation goal")
	}
}

func TestAgentQueryMySQLDesignSourceRevocation(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	attachment := agentAttachmentFixture(1, 128)
	store := NewAgentAttachmentModel(db)
	if err := store.Reserve(ctx, 1, "", attachment, 200<<20); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkReady(ctx, 1, attachment.AttachmentNo); err != nil {
		t.Fatal(err)
	}
	spec := agentRunFixtureSpec(1)
	spec.Request.AttachmentIDs = []string{attachment.AttachmentNo}
	first := agentRunFixtureCreate(t, NewAgentRunModel(db), spec)
	agentRunFixtureComplete(t, db, first.Run.ID)
	next := agentQueryFixtureRun(t, db, 1, first.ConversationNo)
	intent := AgentIntentRecord{Version: 1, Decision: "execute", Plan: AgentIntentPlan{Domain: "architecture", Action: "generate", Workflow: "room_render", Scope: "all", ExpectedOutput: "image"}}
	raw, err := json.Marshal(intent)
	if err != nil || ValidateAgentIntentRecord(intent) != nil {
		t.Fatal("invalid fixture")
	}
	agentQueryExec(t, db, "UPDATE agent_runs SET design_brief_json=? WHERE id=?", string(raw), next.Run.ID)
	receipt := fmt.Sprintf(`{"design_version":%d,"last_run":%d,"items":[{"id":"D1P1R1"}],"sources":[%q],"plan_previews":["D1P1"]}`, first.Run.ID, next.Run.ID, attachment.AttachmentNo)
	agentQueryExec(t, db, "UPDATE agent_messages SET content_json=? WHERE run_id=? AND role='assistant'", receipt, next.Run.ID)
	check := func(want bool) {
		t.Helper()
		got, err := NewAgentQueryModel(db).OwnedRunSnapshot(ctx, 1, next.Run.TaskNo)
		if err != nil || got.DesignSources[attachment.AttachmentNo] != want || len(got.Attachments) != 0 {
			t.Fatalf("invalid source authorization, want %v, error %v", want, err)
		}
	}
	check(true)
	agentQueryExec(t, db, "UPDATE agent_attachments SET deleted_at=CURRENT_TIMESTAMP(3) WHERE attachment_no=?", attachment.AttachmentNo)
	check(false)
	agentQueryExec(t, db, "UPDATE agent_attachments SET deleted_at=NULL,user_id=2 WHERE attachment_no=?", attachment.AttachmentNo)
	check(false)
}

func TestAgentMySQLTaskCenterIsOwnedBoundedAndLatestOnly(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	for _, stmt := range agentMigrationFileStatements(t, "agent_tools_v1_up.sql") {
		agentQueryExec(t, db, stmt)
	}
	run := agentRunFixtureCreate(t, NewAgentRunModel(db), agentRunFixtureSpec(1))
	q := NewAgentQueryModel(db)
	goal := fmt.Sprintf(`{"design_version":%d,"last_run":%d,"intent":{"workflow":"room_render"},"items":[{"id":"D1P1R1"}]}`, run.Run.ID, run.Run.ID)
	agentQueryExec(t, db, "INSERT INTO agent_tasks(user_id,conversation_id,goal_json) VALUES(1,?,?)", run.Run.ConversationID, goal)
	page, err := q.ListOwnedConversations(ctx, 1, "", 10)
	if err != nil || len(page.Items) != 1 || page.Items[0].LastRunID != run.Run.ID || string(page.Items[0].DesignGoal) != goal || page.Items[0].HasDocument {
		t.Fatalf("invalid list or missing owned progress: %+v %v", page, err)
	}
	detail, err := q.OwnedConversationDetail(ctx, 1, run.ConversationNo, "", 2)
	if err != nil || detail.Conversation.LastRunID != page.Items[0].LastRunID || string(detail.Conversation.DesignGoal) != goal {
		t.Fatal("task center disagrees with detail", err)
	}
	other, err := q.ListOwnedConversations(ctx, 2, "", 10)
	if err != nil || len(other.Items) != 0 {
		t.Fatal("foreign task leaked")
	}
	agentRunFixtureComplete(t, db, run.Run.ID)
	get := func(want bool) {
		t.Helper()
		snapshot, err := q.OwnedRunSnapshot(ctx, 1, run.Run.TaskNo)
		if err != nil || snapshot.Run.IsCurrent != want {
			t.Fatalf("current=%v want=%t err=%v", snapshot, want, err)
		}
	}
	get(true)
	spec := agentRunFixtureSpec(1)
	spec.Request.RequestedConversationNo = run.ConversationNo
	agentRunFixtureCreate(t, NewAgentRunModel(db), spec)
	get(false)
}
