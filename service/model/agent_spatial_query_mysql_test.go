package model

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestAgentQueryMySQLSpatialOriginRequiresServerContinuation(t *testing.T) {
	db := agentDrawTestDB(t, true)
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	q := NewAgentQueryModel(db)
	artifacts := NewAgentArtifactModel(db)
	guard := agentDrawFixtureGuard(t, db, 1)
	first := agentArtifactFixtureSuccess(t, db, guard, 1)
	original, err := artifacts.EnsureFromChild(ctx, agentArtifactFixtureInput(guard, first))
	if err != nil || len(original) != 1 {
		t.Fatal("first image", err)
	}
	var parent, conversation string
	if err := db.QueryRow("SELECT r.task_no,c.conversation_no FROM agent_runs r JOIN agent_conversations c ON c.id=r.conversation_id WHERE r.id=?", guard.RunID).Scan(&parent, &conversation); err != nil {
		t.Fatal(err)
	}
	agentRunFixtureComplete(t, db, guard.RunID)
	differentConversation := agentQueryFixtureRun(t, db, 1, "")
	differentAccount := agentQueryFixtureRun(t, db, 2, "")
	revision := agentArtifactRevisionGuard(t, db, conversation, original[0].Artifact.ArtifactNo)
	child := agentArtifactFixtureSuccess(t, db, revision, 1)
	if _, err := artifacts.EnsureFromChild(ctx, agentArtifactFixtureInput(revision, child)); err != nil {
		t.Fatal(err)
	}
	var no string
	if err := db.QueryRow("SELECT task_no FROM agent_runs WHERE id=?", revision.RunID).Scan(&no); err != nil {
		t.Fatal(err)
	}
	brief, err := json.Marshal(AgentIntentRecord{Version: 1, Decision: "execute", Plan: AgentIntentPlan{Domain: "architecture", Action: "generate", Workflow: "design_document", Scope: "all", ExpectedOutput: "pdf"}})
	if err != nil {
		t.Fatal(err)
	}
	key := autoBatchPrefix + parent
	command := "空间核验 " + strings.Repeat("a", 32) + " 1 20"
	selects := func() int {
		t.Helper()
		var name string
		var count int
		if err := db.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Com_select'").Scan(&name, &count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	for _, tc := range []struct {
		name, prompt, key, brief, command string
		parent                            any
		continuation                      bool
	}{
		{"manual", command, "request_user001", string(brief), command, nil, false},
		{"typed", "继续核验空间", "request_user001", string(brief), "", nil, false},
		{"fake-parent", "继续核验空间", "request_user001", string(brief), "", guard.RunID, false},
		{"case-mismatch", "继续核验空间", strings.ToUpper(key), string(brief), "", guard.RunID, false},
		{"different-conversation", "继续核验空间", autoBatchPrefix + differentConversation.Run.TaskNo, string(brief), "", differentConversation.Run.ID, false},
		{"different-account", "继续核验空间", autoBatchPrefix + differentAccount.Run.TaskNo, string(brief), "", differentAccount.Run.ID, false},
		{"missing-intent", "继续核验空间", key, "{}", "", guard.RunID, false},
		{"full-batch", "继续整套出图", key, string(brief), "", guard.RunID, false},
		{"continuation", "继续核验空间", key, string(brief), "", guard.RunID, true},
		{"publication", "重新编排方案册", key, string(brief), "", guard.RunID, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agentQueryExec(t, db, "UPDATE agent_runs SET user_prompt=?,parent_run_id=?,idempotency_key=?,design_brief_json=? WHERE id=?", tc.prompt, tc.parent, tc.key, tc.brief, revision.RunID)
			snapshot, err := q.OwnedRunSnapshot(ctx, 1, no)
			if err != nil || len(snapshot.Artifacts) != 1 {
				t.Fatal("snapshot", err)
			}
			detail, err := q.OwnedConversationDetail(ctx, 1, conversation, "", 1)
			if err != nil || len(detail.Artifacts) != 1 {
				t.Fatal("history", err)
			}
			before := selects()
			list, err := q.ListOwnedConversations(ctx, 1, "", 1)
			if count := selects() - before; count != 4 {
				t.Fatalf("cover added a round trip, SELECT count %d", count)
			}
			if err != nil || len(list.Items) != 1 {
				t.Fatal("list", err)
			}
			for _, a := range []*AgentQueryArtifact{&snapshot.Artifacts[0], &detail.Artifacts[0], detail.Conversation.CoverArtifact, list.Items[0].CoverArtifact} {
				if a == nil || a.SpatialContinuation != tc.continuation || a.SpatialCommand != tc.command {
					t.Fatalf("unexpected spatial classification %+v", a)
				}
			}
		})
	}
}
