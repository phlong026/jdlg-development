package model

import (
	"context"
	"errors"
	"testing"
)

func TestAgentQueryMySQLHistoryCoversStayBoundedAndOwned(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	query := NewAgentQueryModel(db)
	artifacts := NewAgentArtifactModel(db)
	// This is a disposable schema and the success payload is produced by the
	// existing fake drawing fixture. No provider, file store or real wallet.
	db.SetMaxOpenConns(1)
	// ai_tasks may predate the new artifact tables and have a different
	// collation. Joining their task_no columns directly is unsafe.
	agentQueryExec(t, db, "ALTER TABLE ai_tasks MODIFY task_no VARCHAR(32) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci NOT NULL")
	agentQueryExec(t, db, "ALTER TABLE agent_artifacts MODIFY child_ai_task_no VARCHAR(40) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci NOT NULL DEFAULT ''")
	agentQueryExec(t, db, "UPDATE users SET stones=1000000 WHERE id=1")
	var expected []AgentArtifactRecord
	for i := 0; i < 21; i++ {
		g := agentDrawFixtureGuard(t, db, 1)
		child := agentArtifactFixtureSuccess(t, db, g, 1)
		records, err := artifacts.EnsureFromChild(ctx, agentArtifactFixtureInput(g, child))
		if err != nil || len(records) != 1 {
			t.Fatalf("setup cover %d: %v", i, err)
		}
		expected = append(expected, records[0])
		agentRunFixtureComplete(t, db, g.RunID)
		// One old conversation falls outside the rolling creation quota.
		if i == 0 {
			agentQueryExec(t, db, "UPDATE agent_runs SET created_at=created_at-INTERVAL 2 DAY WHERE id=?", g.RunID)
		}
	}
	other := agentQueryFixtureRun(t, db, 2, "")
	outside := expected[0].Artifact
	last := expected[len(expected)-1].Artifact
	prior := expected[len(expected)-2].Artifact

	// Loose legacy edges must not attach a newer Run from another
	// conversation. If chosen, the corrupted row would poison this page.
	agentQueryExec(t, db, `INSERT INTO agent_artifacts
		(artifact_no,conversation_id,run_id,user_id,artifact_type,status)
		VALUES ('art_11111111111111111111111111111111',?,?,1,'image','ready')`, prior.ConversationID, last.RunID)
	// An invalid cover in the lookahead row must not be examined.
	agentQueryExec(t, db, "UPDATE agent_artifacts SET metadata_json='{}' WHERE id=?", outside.ID)
	selects := func() int {
		t.Helper()
		var label string
		var count int
		if err := db.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Com_select'").Scan(&label, &count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	if n := db.Stats().OpenConnections; n != 1 {
		t.Fatalf("counter must share one MySQL session, got %d", n)
	}
	before := selects()
	page, err := query.ListOwnedConversations(ctx, 1, "", 0)
	count := selects() - before
	if err != nil || len(page.Items) != 20 || !page.HasMore || page.NextCursor == "" {
		t.Fatalf("default owned window: %+v %v", page, err)
	}
	for i, item := range page.Items {
		want := expected[len(expected)-1-i].Artifact
		cover := item.CoverArtifact
		if item.UserID != 1 || item.ID != want.ConversationID || cover == nil ||
			cover.Record.Artifact.ArtifactNo != want.ArtifactNo || cover.Record.Artifact.UserID != item.UserID ||
			cover.TaskNo != item.LastRunTaskNo || cover.DownloadImageIndex != 0 {
			t.Fatalf("wrong cover in position %d: %+v", i, item)
		}
	}
	if next, err := query.ListOwnedConversations(ctx, 1, page.NextCursor, 0); next != nil || !errors.Is(err, ErrAgentArtifactInvalid) {
		t.Fatalf("invalid selected artifact must not fall back: %+v %v", next, err)
	}
	for _, tt := range []struct {
		set         string
		arg, oldArg any
		want        error
	}{
		{"user_id=?", 2, 1, ErrAgentRunNotFound},
		{"agent_run_id=?", prior.RunID, last.RunID, ErrAgentRunNotFound},
		{"status=?", "failed", "success", errAgentQueryData},
	} {
		agentQueryExec(t, db, "UPDATE ai_tasks SET "+tt.set+" WHERE task_no=?", tt.arg, last.ChildAITaskNo)
		got, err := query.ListOwnedConversations(ctx, 1, "", 0)
		if got != nil || !errors.Is(err, tt.want) {
			t.Fatalf("%s wrong child handling: %+v %v", tt.set, got, err)
		}
		agentQueryExec(t, db, "UPDATE ai_tasks SET "+tt.set+" WHERE task_no=?", tt.oldArg, last.ChildAITaskNo)
	}
	foreign, err := query.ListOwnedConversations(ctx, 2, "", 0)
	if err != nil || len(foreign.Items) != 1 || foreign.Items[0].LastRunTaskNo != other.Run.TaskNo || foreign.Items[0].CoverArtifact != nil {
		t.Fatalf("other owner sees incorrect history: %+v %v", foreign, err)
	}
	if count != 4 {
		t.Fatalf("20-item first screen issued %d SELECTs; want 4 (anchor, list, covers, children)", count)
	}
}
