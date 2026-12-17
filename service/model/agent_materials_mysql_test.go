package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestAgentMaterialMySQLReadOnly(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	q := NewAgentQueryModel(db)
	g := agentDrawFixtureGuard(t, db, 1)
	child := agentArtifactFixtureSuccess(t, db, g, 1)
	results, err := NewAgentArtifactModel(db).EnsureFromChild(ctx, agentArtifactFixtureInput(g, child))
	if err != nil || len(results) != 1 {
		t.Fatal(err)
	}
	agentRunFixtureComplete(t, db, g.RunID)
	var conv string
	if err := db.QueryRow("SELECT conversation_no FROM agent_conversations WHERE id=?", g.ConversationID).Scan(&conv); err != nil {
		t.Fatal(err)
	}
	attachments := NewAgentAttachmentModel(db)
	input := agentAttachmentFixture(1, 200)
	input.FileKind = "image"
	input.FileName = "图纸.png"
	input.MIMEType = "image/png"
	input.ObjectKey = strings.TrimSuffix(input.ObjectKey, ".pdf") + ".png"
	if err := attachments.Reserve(ctx, 1, conv, input, 200<<20); err != nil {
		t.Fatal(err)
	}
	if err := attachments.MarkReady(ctx, 1, input.AttachmentNo); err != nil {
		t.Fatal(err)
	}
	if v, err := q.OwnedMaterialImages(ctx, 1, conv, []string{input.AttachmentNo}, nil); err != nil || len(v) != 0 {
		t.Fatal("unbound file accepted", err)
	}
	spec := agentRunFixtureSpec(1)
	spec.Request.RequestedConversationNo = conv
	spec.Request.AttachmentIDs = []string{input.AttachmentNo}
	second := agentRunFixtureCreate(t, NewAgentRunModel(db), spec)
	agentRunFixtureComplete(t, db, second.Run.ID)
	other := agentQueryFixtureRun(t, db, 1, "")
	ids := []string{input.AttachmentNo, results[0].Artifact.ArtifactNo}
	state := func() string {
		var snapshot string
		if err := db.QueryRow("SELECT CONCAT_WS(':', stones,(SELECT COUNT(*) FROM stone_records),(SELECT COUNT(*) FROM ai_tasks),(SELECT COUNT(*) FROM agent_runs),(SELECT COUNT(*) FROM agent_model_usage),(SELECT COUNT(*) FROM agent_run_events),(SELECT COUNT(*) FROM agent_artifacts),(SELECT COUNT(*) FROM oss_files),(SELECT COUNT(*) FROM agent_messages)) FROM users WHERE id=1").Scan(&snapshot); err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	before := state()
	for i := 0; i < 2; i++ {
		got, err := q.OwnedMaterialImages(ctx, 1, conv, ids, nil)
		if err != nil || len(got) != 2 || got[ids[0]].ObjectKey != input.ObjectKey || got[ids[1]].AgentStoredObject != results[0].Metadata.Raw || got[ids[1]].Revision != 1 {
			t.Fatalf("existing files not found: %d %v", len(got), err)
		}
	}
	if v, err := q.OwnedMaterialImages(ctx, 2, conv, ids, nil); !errors.Is(err, ErrAgentRunNotFound) || len(v) != 0 {
		t.Fatal("foreign account", err)
	}
	if v, err := q.OwnedMaterialImages(ctx, 1, other.ConversationNo, ids, nil); err != nil || len(v) != 0 {
		t.Fatal("foreign conversation", err)
	}
	for _, tc := range []struct {
		note string
		want bool
	}{{spec.Run.UserPrompt, true}, {spec.Run.UserPrompt + " ", false}, {"INTERNAL_TOOL_PROMPT", false}} {
		selected, err := q.OwnedMaterialImages(ctx, 1, conv, ids, map[string]string{ids[1]: tc.note})
		_, found := selected[ids[1]]
		if err != nil || found != tc.want {
			t.Fatalf("unexpected original user message visibility: %v / %v", found, err)
		}
	}
	if after := state(); after != before {
		t.Fatal("writing, task creation or billing during check:", before, after)
	}
	agentQueryExec(t, db, "UPDATE agent_attachments SET deleted_at=NOW() WHERE attachment_no=?", input.AttachmentNo)
	agentQueryExec(t, db, "UPDATE agent_artifacts SET status='deleted' WHERE artifact_no=?", ids[1])
	if v, err := q.OwnedMaterialImages(ctx, 1, conv, append(ids, fmt.Sprintf("art_%032x", 0)), nil); err != nil || len(v) != 0 {
		t.Fatal("unknown or deleted materials exposed", err)
	}
}
