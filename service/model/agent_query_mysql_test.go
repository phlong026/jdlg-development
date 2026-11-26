package model

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func agentQueryFixtureRun(t *testing.T, db *sql.DB, userID int64, conversation string) *AgentRunRecord {
	t.Helper()
	spec := agentRunFixtureSpec(userID)
	spec.Request.RequestedConversationNo = conversation
	r := agentRunFixtureCreate(t, NewAgentRunModel(db), spec)
	agentRunFixtureComplete(t, db, r.Run.ID)
	return r
}

func agentQueryExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func agentQueryAssistant(t *testing.T, messages []AgentQueryMessage, taskNo string) string {
	t.Helper()
	for _, message := range messages {
		if message.TaskNo == taskNo && message.Role == "assistant" {
			return message.ContentText
		}
	}
	t.Fatalf("missing assistant message for %s", taskNo)
	return ""
}

func TestAgentQueryMySQLSnapshotOrderedReusedAttachmentsAndOwnership(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	attachments := NewAgentAttachmentModel(db)
	a, b := agentAttachmentFixture(1, 200), agentAttachmentFixture(1, 300)
	for _, input := range []*AgentAttachmentRecord{a, b} {
		if err := attachments.Reserve(ctx, 1, "", input, 200<<20); err != nil {
			t.Fatal(err)
		}
		if err := attachments.MarkReady(ctx, 1, input.AttachmentNo); err != nil {
			t.Fatal(err)
		}
	}
	spec := agentRunFixtureSpec(1)
	spec.Request.AttachmentIDs = []string{b.AttachmentNo, a.AttachmentNo}
	first := agentRunFixtureCreate(t, NewAgentRunModel(db), spec)
	agentRunFixtureComplete(t, db, first.Run.ID)
	spec = agentRunFixtureSpec(1)
	spec.Request.RequestedConversationNo = first.ConversationNo
	spec.Request.AttachmentIDs = []string{a.AttachmentNo, b.AttachmentNo}
	second := agentRunFixtureCreate(t, NewAgentRunModel(db), spec)
	visible := "这是用户可见的完整分析。"
	agentQueryExec(t, db, "UPDATE agent_messages SET content_text=?,content_json=? WHERE run_id=? AND role='assistant'", visible, `{"private_reasoning":"must-never-be-read"}`, second.Run.ID)
	agentQueryExec(t, db, "UPDATE agent_run_steps SET tool_arguments_json=?,tool_result_summary=? WHERE run_id=?", "invalid private JSON", "private provider details", second.Run.ID)
	agentQueryExec(t, db, "UPDATE agent_attachments SET openai_file_id='private-file-secret' WHERE user_id=1")
	agentQueryExec(t, db, "INSERT INTO agent_model_usage(run_id,user_id,request_seq,request_status) VALUES(?,1,1,'usage_unknown')", second.Run.ID)
	query := NewAgentQueryModel(db)
	snapshot, err := query.OwnedRunSnapshot(ctx, 1, second.Run.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Run.ID != second.Run.ID || snapshot.Run.ConversationNo != first.ConversationNo || !snapshot.Run.UsageUnknown || len(snapshot.Messages) != 2 ||
		agentQueryAssistant(t, snapshot.Messages, second.Run.TaskNo) != visible || len(snapshot.Steps) != 3 || snapshot.LastEventID != 4 || len(snapshot.Artifacts) != 0 || snapshot.SourceArtifact != nil {
		t.Fatalf("incomplete owned snapshot: %+v", snapshot)
	}
	if len(snapshot.Attachments) != 2 || snapshot.Attachments[0].AttachmentNo != a.AttachmentNo || snapshot.Attachments[1].AttachmentNo != b.AttachmentNo {
		t.Fatal("query did not retain this Run's original attachment order")
	}
	for _, input := range snapshot.Attachments {
		if input.RunID == nil || *input.RunID != first.Run.ID || input.OpenAIFileID != "" {
			t.Fatal("reused attachment binding was changed or temporary provider identity was read")
		}
	}
	if _, err := query.OwnedRunSnapshot(ctx, 2, second.Run.TaskNo); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatalf("foreign snapshot: %v", err)
	}
	if _, err := query.OwnedRunEvents(ctx, 2, second.Run.TaskNo, 0, 10); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatalf("foreign events: %v", err)
	}
	if _, err := query.OwnedConversationDetail(ctx, 2, first.ConversationNo, "", 0); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatalf("foreign conversation: %v", err)
	}
	if page, err := query.ListOwnedConversations(ctx, 2, "", 0); err != nil || len(page.Items) != 0 || page.HasMore || page.NextCursor != "" {
		t.Fatalf("foreign history: %+v %v", page, err)
	}
	for _, test := range []struct{ name, change, restore string }{
		{"owner", "user_id=2", "user_id=1"},
		{"conversation", "conversation_id=999999", "conversation_id=" + int64String(first.Run.ConversationID)},
		{"unbound", "run_id=NULL", "run_id=" + int64String(first.Run.ID)},
		{"deleted", "deleted_at=CURRENT_TIMESTAMP(3)", "deleted_at=NULL"},
		{"not_ready", "parse_status='deleting'", "parse_status='ready'"},
	} {
		t.Run(test.name, func(t *testing.T) {
			agentQueryExec(t, db, "UPDATE agent_attachments SET "+test.change+" WHERE id=?", a.ID)
			if _, err := query.OwnedRunSnapshot(ctx, 1, second.Run.TaskNo); !errors.Is(err, ErrAgentRunNotFound) {
				t.Fatalf("unsafe original attachment accepted: %v", err)
			}
			agentQueryExec(t, db, "UPDATE agent_attachments SET "+test.restore+" WHERE id=?", a.ID)
		})
	}
	agentQueryExec(t, db, "UPDATE agent_conversations SET status='archived' WHERE id=?", first.Run.ConversationID)
	if _, err := query.OwnedRunSnapshot(ctx, 1, second.Run.TaskNo); err != nil {
		t.Fatalf("archived history unreadable: %v", err)
	}
	agentQueryExec(t, db, "UPDATE agent_conversations SET status='deleted' WHERE id=?", first.Run.ConversationID)
	if _, err := query.OwnedRunSnapshot(ctx, 1, second.Run.TaskNo); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatalf("deleted conversation snapshot: %v", err)
	}
	if page, err := query.ListOwnedConversations(ctx, 1, "", 20); err != nil || len(page.Items) != 0 {
		t.Fatalf("deleted conversation list: %+v %v", page, err)
	}
}

func TestAgentQueryMySQLHistoryAnchorDoesNotRepeatOrSkipConversations(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	query := NewAgentQueryModel(db)
	a := agentQueryFixtureRun(t, db, 1, "")
	b := agentQueryFixtureRun(t, db, 1, "")
	c := agentQueryFixtureRun(t, db, 1, "")
	d := agentQueryFixtureRun(t, db, 1, "")
	bLatest := agentQueryFixtureRun(t, db, 1, b.ConversationNo)
	first, err := query.ListOwnedConversations(ctx, 1, "", 2)
	if err != nil || !first.HasMore || len(first.Items) != 2 || first.Items[0].LastRunTaskNo != bLatest.Run.TaskNo || first.Items[1].LastRunTaskNo != d.Run.TaskNo {
		t.Fatalf("initial history order: %+v %v", first, err)
	}
	// A previously seen conversation also has a much older Run. A cursor
	// predicate inside MAX() would incorrectly return that conversation again.
	newB := agentQueryFixtureRun(t, db, 1, b.ConversationNo)
	newA := agentQueryFixtureRun(t, db, 1, a.ConversationNo)
	newConversation := agentQueryFixtureRun(t, db, 1, "")
	agentQueryFixtureRun(t, db, 2, "")
	agentQueryExec(t, db, "UPDATE agent_messages SET created_at='2035-01-01 00:00:00' WHERE run_id=? AND role='user'", newA.Run.ID)
	agentQueryExec(t, db, "UPDATE agent_conversations SET last_message_at='2035-01-01 00:00:00' WHERE id=?", a.Run.ConversationID)
	second, err := query.ListOwnedConversations(ctx, 1, first.NextCursor, 2)
	if err != nil || second.HasMore || second.NextCursor != "" || len(second.Items) != 2 || second.Items[0].LastRunTaskNo != c.Run.TaskNo || second.Items[1].LastRunTaskNo != a.Run.TaskNo {
		t.Fatalf("unstable history continuation: %+v %v", second, err)
	}
	if second.Items[1].LastMessageAt == nil || second.Items[1].LastMessageAt.Year() == 2035 {
		t.Fatal("history timestamp escaped the Run anchor")
	}
	fresh, err := query.ListOwnedConversations(ctx, 1, "", 0)
	if err != nil || fresh.HasMore || len(fresh.Items) != 5 || fresh.Items[0].LastRunTaskNo != newConversation.Run.TaskNo || fresh.Items[1].LastRunTaskNo != newA.Run.TaskNo || fresh.Items[2].LastRunTaskNo != newB.Run.TaskNo {
		t.Fatalf("refresh did not observe new recent Runs: %+v %v", fresh, err)
	}
	if _, err := query.ListOwnedConversations(ctx, 2, first.NextCursor, 2); !errors.Is(err, ErrAgentRunInvalid) {
		t.Fatalf("cross-user cursor accepted: %v", err)
	}
	for _, raw := range []string{"not-base64!", strings.Repeat("a", 1025), base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"u":1,"k":"conversations","a":999999,"r":1,"i":1}`)), base64.RawURLEncoding.EncodeToString([]byte(`{"v":2,"u":1,"k":"conversations","a":1,"r":1,"i":1}`))} {
		if _, err := query.ListOwnedConversations(ctx, 1, raw, 2); !errors.Is(err, ErrAgentRunInvalid) {
			t.Fatalf("invalid cursor accepted: %v", err)
		}
	}
	if _, err := query.OwnedConversationDetail(ctx, 1, a.ConversationNo, first.NextCursor, 2); !errors.Is(err, ErrAgentRunInvalid) {
		t.Fatalf("cursor kind not bound: %v", err)
	}
}

func TestAgentQueryMySQLConversationDetailPagesCompleteRunMessages(t *testing.T) {
	db := agentDrawTestDB(t, true)
	query := NewAgentQueryModel(db)
	ctx := context.Background()
	var runs []*AgentRunRecord
	conversation := ""
	for i := 0; i < 6; i++ {
		run := agentQueryFixtureRun(t, db, 1, conversation)
		conversation = run.ConversationNo
		runs = append(runs, run)
		agentQueryExec(t, db, "UPDATE agent_messages SET content_text=? WHERE run_id=? AND role='assistant'", fmt.Sprintf("完整答案 %d", i), run.Run.ID)
	}
	large := strings.Repeat("汉", (256<<10)/3) + strings.Repeat("x", (256<<10)%3)
	agentQueryExec(t, db, "UPDATE agent_messages SET content_text=? WHERE run_id=? AND role='assistant'", large, runs[5].Run.ID)
	first, err := query.OwnedConversationDetail(ctx, 1, conversation, "", 0)
	if err != nil || !first.HasMore || len(first.Runs) != 3 || len(first.Messages) != 6 || first.Runs[0].ID != runs[5].Run.ID || first.Runs[2].ID != runs[3].Run.ID {
		t.Fatalf("default detail page: %+v %v", first, err)
	}
	if got := agentQueryAssistant(t, first.Messages, runs[5].Run.TaskNo); got != large {
		t.Fatalf("valid visible text truncated: got %d bytes want %d", len(got), len(large))
	}
	for i := 1; i < len(first.Messages); i++ {
		if first.Messages[i-1].SequenceNo >= first.Messages[i].SequenceNo {
			t.Fatal("page messages are not chronological")
		}
	}
	newest := agentQueryFixtureRun(t, db, 1, conversation)
	second, err := query.OwnedConversationDetail(ctx, 1, conversation, first.NextCursor, 0)
	if err != nil || second.HasMore || second.NextCursor != "" || len(second.Runs) != 3 || second.Runs[0].ID != runs[2].Run.ID || second.Runs[2].ID != runs[0].Run.ID || second.Conversation.LastRunTaskNo != runs[5].Run.TaskNo {
		t.Fatalf("detail anchor moved after append: %+v %v", second, err)
	}
	fresh, err := query.OwnedConversationDetail(ctx, 1, conversation, "", 5)
	if err != nil || len(fresh.Runs) != 5 || !fresh.HasMore || fresh.Runs[0].ID != newest.Run.ID {
		t.Fatalf("detail max page: %+v %v", fresh, err)
	}
	other := agentQueryFixtureRun(t, db, 1, "")
	if _, err := query.OwnedConversationDetail(ctx, 1, other.ConversationNo, first.NextCursor, 3); !errors.Is(err, ErrAgentRunInvalid) {
		t.Fatalf("cross-conversation detail cursor accepted: %v", err)
	}
	if _, err := query.OwnedConversationDetail(ctx, 1, conversation, "", 6); !errors.Is(err, ErrAgentRunInvalid) {
		t.Fatalf("unbounded detail page: %v", err)
	}
	if _, err := query.ListOwnedConversations(ctx, 1, "", 51); !errors.Is(err, ErrAgentRunInvalid) {
		t.Fatalf("unbounded conversation page: %v", err)
	}
}

func TestAgentQueryMySQLEventContinuationGapAndTerminalBacklog(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	runs, query := NewAgentRunModel(db), NewAgentQueryModel(db)
	r := agentRunFixtureCreate(t, runs, agentRunFixtureSpec(1))
	first, err := query.OwnedRunEvents(ctx, 1, r.Run.TaskNo, 0, 2)
	if err != nil || len(first.Events) != 2 || first.NextAfterSeq != 2 || first.LastEventID != 4 || !first.HasMore {
		t.Fatalf("initial event page: %+v %v", first, err)
	}
	if _, err := runs.Cancel(ctx, 1, r.Run.TaskNo); err != nil {
		t.Fatal(err)
	}
	page, err := query.OwnedRunEvents(ctx, 1, r.Run.TaskNo, first.NextAfterSeq, 1)
	if err != nil || page.Run.Status != AgentRunStatusCancelled || !page.HasMore || page.NextAfterSeq != 3 || page.LastEventID <= 4 {
		t.Fatalf("terminal Run dropped backlog: %+v %v", page, err)
	}
	lastSeq := page.NextAfterSeq
	for page.HasMore {
		page, err = query.OwnedRunEvents(ctx, 1, r.Run.TaskNo, lastSeq, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range page.Events {
			if event.Seq != lastSeq+1 {
				t.Fatal("event cursor skipped or duplicated an event")
			}
			lastSeq = event.Seq
		}
	}
	if lastSeq != page.LastEventID {
		t.Fatal("terminal drain did not reach head")
	}
	empty, err := query.OwnedRunEvents(ctx, 1, r.Run.TaskNo, lastSeq, 0)
	if err != nil || len(empty.Events) != 0 || empty.HasMore || empty.NextAfterSeq != lastSeq {
		t.Fatalf("caught-up event page: %+v %v", empty, err)
	}
	active := agentRunFixtureCreate(t, runs, agentRunFixtureSpec(1))
	if page, err := query.OwnedRunEvents(ctx, 1, active.Run.TaskNo, 4, 1); err != nil || page.HasMore || len(page.Events) != 0 || AgentRunTerminal(page.Run.Status) {
		t.Fatalf("active at head confused with backlog: %+v %v", page, err)
	}
	if _, err := query.OwnedRunEvents(ctx, 1, r.Run.TaskNo, lastSeq+1, 1); !errors.Is(err, ErrAgentQueryResetRequired) {
		t.Fatalf("future cursor did not request snapshot reset: %v", err)
	}
	agentQueryExec(t, db, "DELETE FROM agent_run_events WHERE run_id=? AND event_seq=3", r.Run.ID)
	if _, err := query.OwnedRunEvents(ctx, 1, r.Run.TaskNo, 2, 2); !errors.Is(err, ErrAgentQueryResetRequired) {
		t.Fatalf("persistent event gap silently skipped: %v", err)
	}
	for name, payload := range map[string]string{"array": "[]", "invalid": "{broken", "oversized": `{"text":"` + strings.Repeat("x", 32<<10) + `"}`} {
		t.Run(name, func(t *testing.T) {
			agentQueryExec(t, db, "UPDATE agent_run_events SET payload_json=? WHERE run_id=? AND event_seq=1", payload, active.Run.ID)
			if _, err := query.OwnedRunEvents(ctx, 1, active.Run.TaskNo, 0, 1); !errors.Is(err, errAgentQueryData) {
				t.Fatalf("malformed event payload accepted: %v", err)
			}
		})
	}
	if _, err := query.OwnedRunEvents(ctx, 1, active.Run.TaskNo, 0, 101); !errors.Is(err, ErrAgentRunInvalid) {
		t.Fatalf("unbounded event page: %v", err)
	}
}

func TestAgentQueryMySQLRepeatableReadKeepsSnapshotAndEventHeadTogether(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	runs, query := NewAgentRunModel(db), NewAgentQueryModel(db)
	r := agentRunFixtureCreate(t, runs, agentRunFixtureSpec(1))
	claim := agentRunFixtureClaim(t, runs)
	before, err := query.OwnedRunSnapshot(ctx, 1, r.Run.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	// Establish the same read-only RR boundary used by each public query, then
	// commit a real writer checkpoint between its individual SELECTs.
	tx, err := query.readTx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	oldRun, err := agentQueryOwnedRun(ctx, tx, 1, r.Run.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	text := "原子提交的可见文字"
	if _, err := runs.Checkpoint(ctx, claim.Run.ID, claim.Run.LeaseOwner, AgentRunCheckpoint{Status: AgentRunStatusValidating, Stage: "read_files", VisibleText: &text, MessageDelta: text,
		Step: &AgentRunStep{StepCode: "read_files", Status: "running", Progress: 10}}); err != nil {
		t.Fatal(err)
	}
	oldMessages, _, err := agentQueryMessages(ctx, tx, oldRun)
	if err != nil {
		t.Fatal(err)
	}
	oldSteps, err := agentQuerySteps(ctx, tx, oldRun)
	if err != nil {
		t.Fatal(err)
	}
	oldHead, err := agentQueryEventHead(ctx, tx, oldRun)
	if err != nil || oldHead != before.LastEventID || agentQueryAssistant(t, oldMessages, r.Run.TaskNo) != "" || oldRun.Status != AgentRunStatusQueued || oldSteps[0].Status != "pending" {
		t.Fatalf("mixed read view after concurrent checkpoint: head=%d old=%d err=%v", oldHead, before.LastEventID, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	after, err := query.OwnedRunSnapshot(ctx, 1, r.Run.TaskNo)
	if err != nil || after.Run.Status != AgentRunStatusValidating || agentQueryAssistant(t, after.Messages, r.Run.TaskNo) != text || after.Steps[0].Status != "running" || after.LastEventID != before.LastEventID+3 {
		t.Fatalf("new read view missed atomic checkpoint: %+v %v", after, err)
	}
	events, err := query.OwnedRunEvents(ctx, 1, r.Run.TaskNo, before.LastEventID, 100)
	if err != nil || events.Run.Status != after.Run.Status || events.LastEventID != after.LastEventID || len(events.Events) != 3 || events.HasMore {
		t.Fatalf("event page head/state disagree: %+v %v", events, err)
	}
	stopped, stop := context.WithCancel(ctx)
	stop()
	if _, err := query.OwnedRunSnapshot(stopped, 1, r.Run.TaskNo); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled read ignored context: %v", err)
	}
}

func TestAgentQueryMySQLMissingSchemaFailsWithoutAutoMigration(t *testing.T) {
	db := agentDrawTestDB(t, true)
	run := agentQueryFixtureRun(t, db, 1, "")
	agentQueryExec(t, db, "DROP TABLE agent_run_events")
	if _, err := NewAgentQueryModel(db).OwnedRunSnapshot(context.Background(), 1, run.Run.TaskNo); err == nil {
		t.Fatal("missing event schema accepted")
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name='agent_run_events'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("read query created schema: %d %v", count, err)
	}
}
