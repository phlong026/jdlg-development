package model

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestAgentQueryMySQLArtifactsUseCompleteChildPositionsAndAnchoredCover(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	query := NewAgentQueryModel(db)
	store := NewAIDrawStore(db)
	artifacts := NewAgentArtifactModel(db)
	guard := agentDrawFixtureGuard(t, db, 1)
	child := agentDrawFixtureCreate(t, store, guard, 3)
	if _, err := store.BeginDispatch(ctx, child.TaskNo); err != nil {
		t.Fatal(err)
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(agentDrawManifest(t, child, 3, false), &payload); err != nil {
		t.Fatal(err)
	}
	var manifest AgentImageManifest
	if err := json.Unmarshal(payload["agent_storage"], &manifest); err != nil {
		t.Fatal(err)
	}
	// Only original slots 0 and 2 are complete, stored out of order. Download
	// uses positions 0 and 1 among complete images, not original slot numbers.
	manifest.Images[1].Preview = nil
	manifest.Images[0], manifest.Images[2] = manifest.Images[2], manifest.Images[0]
	payload["agent_storage"], _ = json.Marshal(manifest)
	result, _ := json.Marshal(payload)
	child, err := store.Settle(ctx, AIDrawSettlement{TaskNo: child.TaskNo, Status: "success", GeneratedCount: 2, ResultPayload: result})
	if err != nil {
		t.Fatal(err)
	}
	parents, err := artifacts.EnsureFromChild(ctx, agentArtifactFixtureInput(guard, child))
	if err != nil || len(parents) != 2 {
		t.Fatalf("sparse successful artifacts: %+v %v", parents, err)
	}
	var taskNo, conversationNo string
	if err := db.QueryRow("SELECT r.task_no,c.conversation_no FROM agent_runs r JOIN agent_conversations c ON c.id=r.conversation_id WHERE r.id=?", guard.RunID).Scan(&taskNo, &conversationNo); err != nil {
		t.Fatal(err)
	}
	snapshot, err := query.OwnedRunSnapshot(ctx, 1, taskNo)
	if err != nil || len(snapshot.Artifacts) != 2 || snapshot.LastEventID != 6 {
		t.Fatalf("artifact snapshot: %+v %v", snapshot, err)
	}
	for _, artifact := range snapshot.Artifacts {
		if artifact.TaskNo != taskNo || artifact.Record.Artifact.ChildAITaskNo != child.TaskNo || artifact.Record.Artifact.VersionNo != 1 || artifact.DownloadImageIndex != artifact.Record.Metadata.ImageIndex/2 {
			t.Fatalf("download index derived from page or original slot: %+v", artifact)
		}
	}
	agentRunFixtureComplete(t, db, guard.RunID)
	// Target conversation will be on the second history page. Its new revision
	// must not replace the anchored older Run or cover before a refresh.
	newerConversation := agentQueryFixtureRun(t, db, 1, "")
	first, err := query.ListOwnedConversations(ctx, 1, "", 1)
	if err != nil || !first.HasMore || first.Items[0].LastRunTaskNo != newerConversation.Run.TaskNo {
		t.Fatalf("cover window setup: %+v %v", first, err)
	}
	var source AgentArtifactRecord
	for _, parent := range parents {
		if parent.Metadata.ImageIndex == 2 {
			source = parent
		}
	}
	revisionGuard := agentArtifactRevisionGuard(t, db, conversationNo, source.Artifact.ArtifactNo)
	revisionChild := agentArtifactFixtureSuccess(t, db, revisionGuard, 1)
	revisions, err := artifacts.EnsureFromChild(ctx, agentArtifactFixtureInput(revisionGuard, revisionChild))
	if err != nil || len(revisions) != 1 {
		t.Fatalf("revision artifact: %+v %v", revisions, err)
	}
	var revisionTaskNo string
	if err := db.QueryRow("SELECT task_no FROM agent_runs WHERE id=?", revisionGuard.RunID).Scan(&revisionTaskNo); err != nil {
		t.Fatal(err)
	}
	revision, err := query.OwnedRunSnapshot(ctx, 1, revisionTaskNo)
	if err != nil || revision.SourceArtifact == nil || revision.SourceArtifact.Record.Artifact.ArtifactNo != source.Artifact.ArtifactNo || revision.SourceArtifact.DownloadImageIndex != 1 ||
		len(revision.Artifacts) != 1 || revision.Artifacts[0].Record.ParentArtifactNo != source.Artifact.ArtifactNo || revision.Artifacts[0].Record.Artifact.VersionNo != 2 {
		t.Fatalf("source/version query lost history: %+v %v", revision, err)
	}
	second, err := query.ListOwnedConversations(ctx, 1, first.NextCursor, 1)
	if err != nil || second.HasMore || len(second.Items) != 1 || second.Items[0].LastRunTaskNo != taskNo || second.Items[0].CoverArtifact == nil ||
		second.Items[0].CoverArtifact.Record.Artifact.ChildAITaskNo != child.TaskNo || second.Items[0].CoverArtifact.Record.Artifact.VersionNo != 1 {
		t.Fatalf("cover escaped anchor: %+v %v", second, err)
	}
	if fresh, err := query.ListOwnedConversations(ctx, 1, "", 1); err != nil || fresh.Items[0].LastRunTaskNo != revisionTaskNo || fresh.Items[0].CoverArtifact == nil || fresh.Items[0].CoverArtifact.Record.Artifact.VersionNo != 2 {
		t.Fatalf("fresh cover did not show revision: %+v %v", fresh, err)
	}
	detail, err := query.OwnedConversationDetail(ctx, 1, conversationNo, "", 1)
	if err != nil || !detail.HasMore || len(detail.Artifacts) != 1 || detail.Artifacts[0].TaskNo != revisionTaskNo {
		t.Fatalf("detail artifact Run window: %+v %v", detail, err)
	}
	older, err := query.OwnedConversationDetail(ctx, 1, conversationNo, detail.NextCursor, 1)
	if err != nil || older.HasMore || len(older.Artifacts) != 2 || older.Artifacts[0].TaskNo != taskNo {
		t.Fatalf("detail old artifact window: %+v %v", older, err)
	}
	// Same-owner conversation metadata cannot authorize a child owned by someone
	// else or a child that is no longer successful.
	agentQueryExec(t, db, "UPDATE ai_tasks SET user_id=2 WHERE task_no=?", child.TaskNo)
	if _, err := query.OwnedRunSnapshot(ctx, 1, taskNo); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatalf("foreign child exposed: %v", err)
	}
	agentQueryExec(t, db, "UPDATE ai_tasks SET user_id=1,status='failed' WHERE task_no=?", child.TaskNo)
	if _, err := query.OwnedRunSnapshot(ctx, 1, taskNo); !errors.Is(err, errAgentQueryData) {
		t.Fatalf("non-success child exposed: %v", err)
	}
	agentQueryExec(t, db, "UPDATE ai_tasks SET status='success' WHERE task_no=?", child.TaskNo)
	agentQueryExec(t, db, "UPDATE agent_artifacts SET user_id=2 WHERE artifact_no=?", source.Artifact.ArtifactNo)
	if _, err := query.OwnedRunSnapshot(ctx, 1, revisionTaskNo); !errors.Is(err, errAgentQueryData) {
		t.Fatalf("revision with foreign parent accepted: %v", err)
	}
	agentQueryExec(t, db, "UPDATE agent_artifacts SET user_id=1 WHERE artifact_no=?", source.Artifact.ArtifactNo)
	// Isolate the request's source ownership check from the revision-parent
	// integrity check above by pointing it at the other independent image.
	foreignSource := parents[0].Artifact.ArtifactNo
	if foreignSource == source.Artifact.ArtifactNo {
		foreignSource = parents[1].Artifact.ArtifactNo
	}
	forged := revision.Request
	forged.SourceArtifactID = foreignSource
	forgedJSON, _ := json.Marshal(forged)
	agentQueryExec(t, db, "UPDATE agent_artifacts SET user_id=2 WHERE artifact_no=?", foreignSource)
	agentQueryExec(t, db, "UPDATE agent_messages SET content_json=? WHERE run_id=? AND role='user'", string(forgedJSON), revisionGuard.RunID)
	if _, err := query.OwnedRunSnapshot(ctx, 1, revisionTaskNo); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatalf("original request's foreign source accepted: %v", err)
	}
	originalJSON, _ := json.Marshal(revision.Request)
	agentQueryExec(t, db, "UPDATE agent_messages SET content_json=? WHERE run_id=? AND role='user'", string(originalJSON), revisionGuard.RunID)
	agentQueryExec(t, db, "UPDATE agent_artifacts SET user_id=1 WHERE artifact_no=?", foreignSource)
	manifest.Images[0].Raw.ObjectKey = strings.Replace(manifest.Images[0].Raw.ObjectKey, "/results/1/", "/results/2/", 1)
	payload["agent_storage"], _ = json.Marshal(manifest)
	badPayload, _ := json.Marshal(payload)
	agentQueryExec(t, db, "UPDATE ai_tasks SET result_payload=? WHERE task_no=?", string(badPayload), child.TaskNo)
	if _, err := query.OwnedRunSnapshot(ctx, 1, taskNo); err == nil {
		t.Fatal("foreign object namespace accepted in successful child manifest")
	}
	if got := agentArtifactFixtureCount(t, db, "artifacts"); got != 3 {
		t.Fatalf("read queries changed artifacts: %d", got)
	}
	if got := agentArtifactFixtureCount(t, db, "events"); got != 3 {
		t.Fatalf("read queries emitted artifact events: %d", got)
	}
}

// Recreate historical multi-child results only in the isolated fixture. Each
// child follows the real creation, settlement and private-manifest path; the
// test groups completed rows for reading, never changes the live write cap.
func TestAgentQueryMySQLExistingFourthResultAndOverflow(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	query := NewAgentQueryModel(db)
	artifacts := NewAgentArtifactModel(db)
	first := agentDrawFixtureGuard(t, db, 1)
	var runNo, conversation string
	if err := db.QueryRow("SELECT r.task_no,c.conversation_no FROM agent_runs r JOIN agent_conversations c ON c.id=r.conversation_id WHERE r.id=?", first.RunID).Scan(&runNo, &conversation); err != nil {
		t.Fatal(err)
	}
	add := func(g AIDrawAgentGuard, n int64) string {
		t.Helper()
		child := agentArtifactFixtureSuccess(t, db, g, n)
		if _, err := artifacts.EnsureFromChild(ctx, agentArtifactFixtureInput(g, child)); err != nil {
			t.Fatal(err)
		}
		agentRunFixtureComplete(t, db, g.RunID)
		if g.RunID != first.RunID {
			agentQueryExec(t, db, "UPDATE ai_tasks SET agent_run_id=? WHERE task_no=?", first.RunID, child.TaskNo)
			agentQueryExec(t, db, "UPDATE agent_artifacts SET run_id=?,conversation_id=? WHERE run_id=?", first.RunID, first.ConversationID, g.RunID)
		}
		return child.TaskNo
	}
	add(first, 3)
	fourth := add(agentDrawFixtureGuard(t, db, 1), 1)
	snap, err := query.OwnedRunSnapshot(ctx, 1, runNo)
	if err != nil {
		t.Fatalf("fourth result made the original task unreadable: %v", err)
	}
	if len(snap.Artifacts) != 4 || snap.Artifacts[3].Record.Artifact.ChildAITaskNo != fourth || snap.Artifacts[3].DownloadImageIndex != 0 {
		t.Fatal("fourth result did not keep its own child and slot")
	}
	if _, err := query.OwnedRunSnapshot(ctx, 2, runNo); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatalf("foreign run: %v", err)
	}
	if _, err := query.OwnedConversationDetail(ctx, 2, conversation, "", 1); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatalf("foreign history: %v", err)
	}
	add(agentDrawFixtureGuard(t, db, 1), 3)
	add(agentDrawFixtureGuard(t, db, 1), 2)
	before := agentDrawBalance(t, db, 1)
	nine, err := query.OwnedRunSnapshot(ctx, 1, runNo)
	if err != nil || len(nine.Artifacts) != 9 || nine.Run.ArtifactsTruncated || agentDrawBalance(t, db, 1) != before {
		t.Fatalf("nine results: %v", err)
	}
	add(agentDrawFixtureGuard(t, db, 1), 1)
	before = agentDrawBalance(t, db, 1)
	ten, err := query.OwnedRunSnapshot(ctx, 1, runNo)
	if err != nil || len(ten.Artifacts) != 9 || !ten.Run.ArtifactsTruncated {
		t.Fatalf("overflow lost the readable part: %v", err)
	}
	page, err := query.OwnedConversationDetail(ctx, 1, conversation, "", 1)
	if err != nil || len(page.Artifacts) != 9 || len(page.Runs) != 1 || !page.Runs[0].ArtifactsTruncated {
		t.Fatalf("history unavailable: %v", err)
	}
	for i, a := range nine.Artifacts {
		if id := a.Record.Artifact.ArtifactNo; id != ten.Artifacts[i].Record.Artifact.ArtifactNo || id != page.Artifacts[i].Record.Artifact.ArtifactNo {
			t.Fatal("inconsistent artifact order")
		}
	}
	if agentDrawBalance(t, db, 1) != before || agentArtifactFixtureCount(t, db, "artifacts") != 10 {
		t.Fatal("history read mutated results or balance")
	}
	agentQueryExec(t, db, "UPDATE ai_tasks SET user_id=2 WHERE task_no=?", fourth)
	if _, err := query.OwnedRunSnapshot(ctx, 1, runNo); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatalf("foreign child: %v", err)
	}
}
