package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
)

func agentRunFixtureSpec(userID int64) AgentRunCreateSpec {
	id := strings.ReplaceAll(uuid.NewString(), "-", "")
	digest := sha256.Sum256([]byte(id))
	return AgentRunCreateSpec{
		Run:               AgentRun{TaskNo: "run_" + id, UserID: userID, ModelCode: "model_test", ProviderCode: "provider_test", ModelID: "gpt-test", UserPrompt: "根据资料分析这个建筑方案。", IdempotencyKey: "request_" + id},
		NewConversationNo: "conv_" + id, Title: "建筑方案分析",
		Request: AgentRunRequestMeta{RequestDigest: hex.EncodeToString(digest[:])},
	}
}

func agentRunFixtureSeal(seed AgentRunSeed) (string, error) {
	return "test-sealed:" + seed.Record.Run.TaskNo, nil
}

func agentProjectContextFixtureMigration(t *testing.T, db *sql.DB) {
	t.Helper()
	raw, err := os.ReadFile("../sql/agent_project_context_v1_up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range strings.Split(string(raw), ";") {
		lines := make([]string, 0)
		for _, line := range strings.Split(statement, "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), "--") {
				lines = append(lines, line)
			}
		}
		if statement = strings.TrimSpace(strings.Join(lines, "\n")); statement != "" {
			if _, err := db.Exec(statement); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func agentRunFixtureCreate(t *testing.T, m *AgentRunModel, spec AgentRunCreateSpec) *AgentRunRecord {
	t.Helper()
	r, err := m.Create(context.Background(), spec, agentRunFixtureSeal)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func agentRunFixtureComplete(t *testing.T, db *sql.DB, id int64) {
	t.Helper()
	if _, err := db.Exec("UPDATE agent_runs SET status='completed',context_ciphertext=NULL,lease_owner='',lease_until=NULL,completed_at=CURRENT_TIMESTAMP(3) WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
}

func agentRunTestCount(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	switch table {
	case "agent_runs", "agent_conversations", "agent_messages", "agent_run_steps", "agent_run_events":
	default:
		t.Fatal("invalid Run fixture table")
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestAgentRunMySQLConcurrentIdempotencyAndAdmission(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentRunModel(db)
	ctx := context.Background()
	spec := agentRunFixtureSpec(1)
	var seals atomic.Int32
	seal := func(seed AgentRunSeed) (string, error) { seals.Add(1); return agentRunFixtureSeal(seed) }
	type outcome struct {
		r   *AgentRunRecord
		err error
	}
	start := make(chan struct{})
	results := make(chan outcome, 12)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; r, err := m.Create(ctx, spec, seal); results <- outcome{r, err} }()
	}
	close(start)
	wg.Wait()
	close(results)
	var id int64
	for result := range results {
		if result.err != nil || result.r == nil {
			t.Fatalf("concurrent replay: %+v", result)
		}
		if id == 0 {
			id = result.r.Run.ID
		}
		if result.r.Run.ID != id || result.r.Request.RequestDigest != spec.Request.RequestDigest {
			t.Fatal("idempotency created distinct Runs")
		}
	}
	if seals.Load() != 1 {
		t.Fatalf("seal executed %d times", seals.Load())
	}
	for table, want := range map[string]int{"agent_conversations": 1, "agent_runs": 1, "agent_messages": 2, "agent_run_steps": 3, "agent_run_events": 4} {
		if got := agentRunTestCount(t, db, table); got != want {
			t.Fatalf("%s = %d, want %d", table, got, want)
		}
	}
	if _, err := m.ByIdempotency(ctx, 2, spec.Run.IdempotencyKey); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatalf("cross-user replay: %v", err)
	}
	if _, err := m.Find(ctx, 2, spec.Run.TaskNo); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatalf("cross-user read: %v", err)
	}
	changed := spec
	changed.Request.RequestDigest = strings.Repeat("e", 64)
	if _, err := m.Create(ctx, changed, seal); !errors.Is(err, ErrAgentRunConflict) {
		t.Fatalf("changed digest: %v", err)
	}
	changed = spec
	changed.Run.IdempotencyKey = strings.ToUpper(spec.Run.IdempotencyKey)
	if _, err := m.Create(ctx, changed, seal); !errors.Is(err, ErrAgentRunConflict) {
		t.Fatalf("case-insensitive index collision: %v", err)
	}
	if _, err := m.ByIdempotency(ctx, 1, changed.Run.IdempotencyKey); !errors.Is(err, ErrAgentRunConflict) {
		t.Fatalf("case-insensitive replay lookup: %v", err)
	}
	// A legitimate replay precedes mutable validation and never reruns sealing.
	if _, err := db.Exec("UPDATE agent_conversations SET status='archived' WHERE last_run_id=?", id); err != nil {
		t.Fatal(err)
	}
	changed = spec
	changed.Run.ModelCode = "invalid model"
	changed.Run.UserPrompt = ""
	if r, err := m.Create(ctx, changed, nil); err != nil || r.Run.ID != id {
		t.Fatalf("replay revalidated mutable input: %+v %v", r, err)
	}
	if seals.Load() != 1 {
		t.Fatal("replay resealed context")
	}
	start = make(chan struct{})
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := m.Create(ctx, agentRunFixtureSpec(1), agentRunFixtureSeal)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	accepted, rejected := 0, 0
	for err := range errs {
		if err == nil {
			accepted++
		} else if errors.Is(err, ErrAgentRunQuota) {
			rejected++
		} else {
			t.Fatal(err)
		}
	}
	if accepted != 1 || rejected != 7 || agentRunTestCount(t, db, "agent_runs") != 2 {
		t.Fatalf("active quota accepted=%d rejected=%d", accepted, rejected)
	}
	if _, err := db.Exec("UPDATE agent_runs SET status='completed'"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 18; i++ {
		r := agentRunFixtureCreate(t, m, agentRunFixtureSpec(1))
		agentRunFixtureComplete(t, db, r.Run.ID)
	}
	if _, err := m.Create(ctx, agentRunFixtureSpec(1), agentRunFixtureSeal); !errors.Is(err, ErrAgentRunQuota) {
		t.Fatalf("rolling daily quota: %v", err)
	}
	if _, err := db.Exec("UPDATE agent_runs SET created_at=CURRENT_TIMESTAMP(3)-INTERVAL 25 HOUR WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	agentRunFixtureCreate(t, m, agentRunFixtureSpec(1))
}

func TestAgentRunMySQLBindsProjectWithNewConversationAtomically(t *testing.T) {
	db := agentAttachmentTestDB(t)
	agentProjectContextFixtureMigration(t, db)
	m := NewAgentRunModel(db)
	spec := agentRunFixtureSpec(1)
	spec.ProjectContext = &AgentProjectContextBinding{ProjectID: "project_0123456789abcdef", Project: json.RawMessage(`{"name":"张宅"}`), Notes: json.RawMessage(`[{"note_id":"note_0123456789abcdef","title":"客厅","body":"保留挑空"}]`), Source: "project_notes"}
	record := agentRunFixtureCreate(t, m, spec)
	var projectID, projectJSON, notesJSON string
	if err := db.QueryRow(`SELECT project_id,project_json,notes_json FROM agent_project_contexts WHERE conversation_id=? AND user_id=?`, record.Run.ConversationID, int64(1)).Scan(&projectID, &projectJSON, &notesJSON); err != nil || projectID != spec.ProjectContext.ProjectID || !strings.Contains(projectJSON, "张宅") || !strings.Contains(notesJSON, "保留挑空") {
		t.Fatalf("project context was not committed with the conversation: id=%s project=%s notes=%s err=%v", projectID, projectJSON, notesJSON, err)
	}
	rollback := agentRunFixtureSpec(1)
	rollback.ProjectContext = &AgentProjectContextBinding{ProjectID: "project_fedcba9876543210", Project: json.RawMessage(`{"name":"李宅"}`), Notes: json.RawMessage(`[]`), Source: "project_notes"}
	if _, err := m.Create(context.Background(), rollback, func(AgentRunSeed) (string, error) { return "", errors.New("seal rejected") }); err == nil {
		t.Fatal("seal failure unexpectedly committed project binding")
	}
	var contexts int
	if err := db.QueryRow(`SELECT COUNT(*) FROM agent_project_contexts`).Scan(&contexts); err != nil || contexts != 1 {
		t.Fatalf("rollback left a project context: count=%d err=%v", contexts, err)
	}
}

func TestAgentProjectContextMySQLCannotRebindConversationAcrossProjects(t *testing.T) {
	db := agentAttachmentTestDB(t)
	agentProjectContextFixtureMigration(t, db)
	run := agentRunFixtureCreate(t, NewAgentRunModel(db), agentRunFixtureSpec(1))
	contexts := NewAgentProjectContextModel(db)
	conversation := run.ConversationNo
	first, err := contexts.Bind(context.Background(), 1, conversation, "project_0123456789abcdef", json.RawMessage(`{"name":"张宅"}`), json.RawMessage(`[]`), "project_notes")
	if err != nil {
		t.Fatal(err)
	}
	if replay, err := contexts.Bind(context.Background(), 1, conversation, "project_0123456789abcdef", json.RawMessage(`{"name":"不应覆盖"}`), json.RawMessage(`[]`), "project_notes"); err != nil || string(replay.Project) != string(first.Project) {
		t.Fatalf("same-project bind must be idempotent: %+v %v", replay, err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := contexts.Bind(context.Background(), 1, conversation, "project_fedcba9876543210", json.RawMessage(`{"name":"李宅"}`), json.RawMessage(`[]`), "project_notes")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if !errors.Is(err, ErrAgentProjectContextConflict) {
			t.Fatalf("cross-project rebind error=%v", err)
		}
	}
	bound, err := contexts.Get(context.Background(), 1, conversation)
	if err != nil || bound.ProjectID != "project_0123456789abcdef" || !strings.Contains(string(bound.Project), "张宅") {
		t.Fatalf("cross-project race changed durable binding: %+v %v", bound, err)
	}
}

func TestAgentRunMySQLAdmissionRollbackAttachmentOrderAndReuse(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentRunModel(db)
	attachments := NewAgentAttachmentModel(db)
	ctx := context.Background()
	a, b, foreign := agentAttachmentFixture(1, 200), agentAttachmentFixture(1, 300), agentAttachmentFixture(2, 100)
	for _, file := range []*AgentAttachmentRecord{a, b, foreign} {
		if err := attachments.Reserve(ctx, file.UserID, "", file, 200<<20); err != nil {
			t.Fatal(err)
		}
		if err := attachments.MarkReady(ctx, file.UserID, file.AttachmentNo); err != nil {
			t.Fatal(err)
		}
	}
	spec := agentRunFixtureSpec(1)
	spec.Request.AttachmentIDs = []string{b.AttachmentNo, a.AttachmentNo}
	bad := spec
	bad.Request.AttachmentIDs = []string{a.AttachmentNo, foreign.AttachmentNo}
	if _, err := m.Create(ctx, bad, agentRunFixtureSeal); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatalf("foreign attachment: %v", err)
	}
	for _, table := range []string{"agent_runs", "agent_conversations", "agent_messages", "agent_run_steps", "agent_run_events"} {
		if agentRunTestCount(t, db, table) != 0 {
			t.Fatalf("partial rows in %s", table)
		}
	}
	sealFailure := errors.New("fixture seal failed")
	if _, err := m.Create(ctx, spec, func(AgentRunSeed) (string, error) { return "", sealFailure }); !errors.Is(err, sealFailure) {
		t.Fatalf("seal failure: %v", err)
	}
	if agentRunTestCount(t, db, "agent_runs") != 0 || agentRunTestCount(t, db, "agent_conversations") != 0 {
		t.Fatal("failed seal retained Run or conversation")
	}
	for _, file := range []*AgentAttachmentRecord{a, b} {
		stored, err := attachments.GetOwned(ctx, 1, file.AttachmentNo)
		if err != nil || stored.RunID != nil || stored.ConversationID != nil {
			t.Fatalf("rolled back binding: %+v %v", stored, err)
		}
	}
	var seed AgentRunSeed
	r, err := m.Create(ctx, spec, func(s AgentRunSeed) (string, error) { seed = s; return agentRunFixtureSeal(s) })
	if err != nil {
		t.Fatal(err)
	}
	if len(seed.Attachments) != 2 || seed.Attachments[0].AttachmentNo != b.AttachmentNo || seed.Attachments[1].AttachmentNo != a.AttachmentNo || len(seed.History) != 0 {
		t.Fatalf("semantic order lost: %+v", seed.Attachments)
	}
	if _, err := attachments.BeginDelete(ctx, 1, a.AttachmentNo, false); !errors.Is(err, ErrAgentAttachmentConflict) {
		t.Fatalf("bound attachment deleted: %v", err)
	}
	agentRunFixtureComplete(t, db, r.Run.ID)
	next := agentRunFixtureSpec(1)
	next.Request.RequestedConversationNo = r.ConversationNo
	next.Request.AttachmentIDs = []string{a.AttachmentNo, b.AttachmentNo}
	reused, err := m.Create(ctx, next, func(s AgentRunSeed) (string, error) { seed = s; return agentRunFixtureSeal(s) })
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range seed.Attachments {
		if file.RunID == nil || *file.RunID != r.Run.ID || file.ConversationID == nil || *file.ConversationID != r.Run.ConversationID {
			t.Fatal("reuse overwrote original historical binding")
		}
	}
	if reused.Run.ConversationID != r.Run.ConversationID || seed.Attachments[0].AttachmentNo != a.AttachmentNo {
		t.Fatal("same-conversation reuse failed")
	}
	agentRunFixtureComplete(t, db, reused.Run.ID)
	start := make(chan struct{})
	errs := make(chan error, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := agentRunFixtureSpec(1)
			s.Request.RequestedConversationNo = r.ConversationNo
			<-start
			_, err := m.Create(ctx, s, agentRunFixtureSeal)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	accepted, conflicts := 0, 0
	for err := range errs {
		if err == nil {
			accepted++
		} else if errors.Is(err, ErrAgentRunConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if accepted != 1 || conflicts != 7 {
		t.Fatalf("conversation mutual exclusion: accepted=%d conflicts=%d", accepted, conflicts)
	}
}

func TestAgentRunMySQLAttachmentDeletionRace(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentRunModel(db)
	attachments := NewAgentAttachmentModel(db)
	ctx := context.Background()
	for i := 0; i < 12; i++ {
		file := agentAttachmentFixture(1, 100)
		if err := attachments.Reserve(ctx, 1, "", file, 200<<20); err != nil {
			t.Fatal(err)
		}
		if err := attachments.MarkReady(ctx, 1, file.AttachmentNo); err != nil {
			t.Fatal(err)
		}
		spec := agentRunFixtureSpec(1)
		spec.MaxActivePerUser = 100
		spec.MaxRunsPerUserDay = 100
		spec.Request.AttachmentIDs = []string{file.AttachmentNo}
		start := make(chan struct{})
		create := make(chan error, 1)
		remove := make(chan error, 1)
		go func() { <-start; _, err := m.Create(ctx, spec, agentRunFixtureSeal); create <- err }()
		go func() { <-start; _, err := attachments.BeginDelete(ctx, 1, file.AttachmentNo, false); remove <- err }()
		close(start)
		createErr, deleteErr := <-create, <-remove
		stored, err := attachments.GetOwned(ctx, 1, file.AttachmentNo)
		if err != nil {
			t.Fatal(err)
		}
		if createErr == nil {
			if !errors.Is(deleteErr, ErrAgentAttachmentConflict) || stored.RunID == nil || stored.ParseStatus != "ready" || stored.DeletedAt != nil {
				t.Fatalf("create winner lost file: %+v %v", stored, deleteErr)
			}
		} else if deleteErr == nil {
			if !errors.Is(createErr, ErrAgentRunConflict) || stored.RunID != nil || stored.ParseStatus != "deleting" {
				t.Fatalf("delete winner referenced: %+v %v", stored, createErr)
			}
			if _, err := m.ByIdempotency(ctx, 1, spec.Run.IdempotencyKey); !errors.Is(err, ErrAgentRunNotFound) {
				t.Fatalf("losing creation persisted: %v", err)
			}
		} else {
			t.Fatalf("neither race operation succeeded: %v / %v", createErr, deleteErr)
		}
	}
}

func TestAgentRunMySQLSourceArtifactAndBoundedCompletedHistory(t *testing.T) {
	db := agentAttachmentTestDB(t)
	m := NewAgentRunModel(db)
	ctx := context.Background()
	base := agentRunFixtureSpec(1)
	base.Run.ModelCode = strings.Repeat("a", 33)
	r := agentRunFixtureCreate(t, m, base)
	agentRunFixtureComplete(t, db, r.Run.ID)
	artifactNo := "art_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := db.Exec("INSERT INTO agent_artifacts(artifact_no,conversation_id,run_id,user_id,artifact_type,title) VALUES(?,?,?,?,?,?)", artifactNo, r.Run.ConversationID, r.Run.ID, 1, "image", "方案图"); err != nil {
		t.Fatal(err)
	}
	// A ready image remains reusable when the final model summary failed.
	if _, err := db.Exec("UPDATE agent_runs SET status='failed' WHERE id=?", r.Run.ID); err != nil {
		t.Fatal(err)
	}
	next := agentRunFixtureSpec(1)
	next.Run.ModelCode = strings.Repeat("b", 64)
	next.Run.ModelID = strings.Repeat("模", 128) // A03's VARCHAR/validation limit is characters.
	next.Request.RequestedConversationNo = r.ConversationNo
	next.Request.SourceArtifactID = artifactNo
	var seed AgentRunSeed
	reused, err := m.Create(ctx, next, func(s AgentRunSeed) (string, error) { seed = s; return agentRunFixtureSeal(s) })
	if err != nil {
		t.Fatal(err)
	}
	if seed.SourceArtifact == nil || reused.Run.ParentRunID == nil || *reused.Run.ParentRunID != r.Run.ID {
		t.Fatal("ready image lost its parent chain")
	}
	agentRunFixtureComplete(t, db, reused.Run.ID)
	bad := agentRunFixtureSpec(2)
	bad.Request.SourceArtifactID = artifactNo
	if _, err := m.Create(ctx, bad, agentRunFixtureSeal); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatalf("cross-user source accepted: %v", err)
	}
	bad = agentRunFixtureSpec(1)
	bad.Request.SourceArtifactID = artifactNo
	if _, err := m.Create(ctx, bad, agentRunFixtureSeal); !errors.Is(err, ErrAgentRunNotFound) {
		t.Fatalf("cross-conversation source accepted: %v", err)
	}
	if _, err := db.Exec("UPDATE agent_artifacts SET status='pending' WHERE artifact_no=?", artifactNo); err != nil {
		t.Fatal(err)
	}
	bad = agentRunFixtureSpec(1)
	bad.Request.RequestedConversationNo = r.ConversationNo
	bad.Request.SourceArtifactID = artifactNo
	if _, err := m.Create(ctx, bad, agentRunFixtureSeal); !errors.Is(err, ErrAgentRunConflict) {
		t.Fatalf("unready source accepted: %v", err)
	}
	// Seed a long visible history, plus failed and internal messages that must
	// not enter model history. The seed is test data, not a second write path.
	sequence := uint64(4)
	for i := 0; i < 9; i++ {
		s := agentRunFixtureSpec(1)
		result, err := db.Exec("INSERT INTO agent_runs(task_no,conversation_id,user_id,model_code,provider_code,model_id,user_prompt,idempotency_key,status) VALUES(?,?,?,?,?,?,?,?,?)", s.Run.TaskNo, r.Run.ConversationID, 1, s.Run.ModelCode, s.Run.ProviderCode, s.Run.ModelID, "seed", s.Run.IdempotencyKey, "completed")
		if err != nil {
			t.Fatal(err)
		}
		historyID, err := result.LastInsertId()
		if err != nil {
			t.Fatal(err)
		}
		for _, role := range []string{"user", "assistant"} {
			sequence++
			text := fmt.Sprintf("visible-%d-%s:", i, role) + strings.Repeat("中文资料", 1200)
			if _, err := db.Exec("INSERT INTO agent_messages(conversation_id,run_id,user_id,role,content_text,content_json,sequence_no) VALUES(?,?,?,?,?,?,?)", r.Run.ConversationID, historyID, 1, role, text, `{"private_reasoning":"never include this"}`, sequence); err != nil {
				t.Fatal(err)
			}
		}
	}
	sequence++
	if _, err := db.Exec("INSERT INTO agent_messages(conversation_id,run_id,user_id,role,content_text,sequence_no) VALUES(?,?,1,'assistant','FAILED_HISTORY_MUST_NOT_APPEAR',?)", r.Run.ConversationID, r.Run.ID, sequence); err != nil {
		t.Fatal(err)
	}
	sequence++
	if _, err := db.Exec("INSERT INTO agent_messages(conversation_id,run_id,user_id,role,content_text,sequence_no) VALUES(?,?,1,'system','PRIVATE_REASONING_MUST_NOT_APPEAR',?)", r.Run.ConversationID, reused.Run.ID, sequence); err != nil {
		t.Fatal(err)
	}
	historySpec := agentRunFixtureSpec(1)
	historySpec.Request.RequestedConversationNo = r.ConversationNo
	historySpec.MaxRunsPerUserDay = 100
	latest, err := m.Create(ctx, historySpec, func(s AgentRunSeed) (string, error) { seed = s; return agentRunFixtureSeal(s) })
	if err != nil {
		t.Fatal(err)
	}
	if len(seed.History) == 0 || len(seed.History) > 12 {
		t.Fatalf("history count %d", len(seed.History))
	}
	total := 0
	last := uint64(0)
	for _, message := range seed.History {
		total += len(message.ContentText)
		if message.RunID == latest.Run.ID || message.SequenceNo <= last || message.ContentJSON != "" || !utf8.ValidString(message.ContentText) || strings.Contains(message.ContentText, "MUST_NOT_APPEAR") || strings.Contains(message.ContentText, "private_reasoning") {
			t.Fatalf("unsafe history entry: %+v", message)
		}
		last = message.SequenceNo
	}
	if total > 32<<10 || !strings.Contains(seed.History[len(seed.History)-1].ContentText, "visible-8-assistant") {
		t.Fatalf("history budget or tail wrong: bytes=%d last=%s", total, seed.History[len(seed.History)-1].ContentText[:20])
	}
}
