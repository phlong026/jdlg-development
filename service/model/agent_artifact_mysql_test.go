package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func agentArtifactFixtureInput(g AIDrawAgentGuard, task *AIDrawTask) AgentArtifactEnsureInput {
	return AgentArtifactEnsureInput{UserID: task.UserID, Guard: g, ChildTaskNo: task.TaskNo, SourceArtifactID: g.SourceArtifactID, Title: "现代中式别墅效果图", Description: "依据需求生成的庭院与建筑方案。"}
}

func agentArtifactFixtureSuccess(t *testing.T, db *sql.DB, g AIDrawAgentGuard, count int64) *AIDrawTask {
	t.Helper()
	m := NewAIDrawStore(db)
	task := agentDrawFixtureCreate(t, m, g, count)
	if _, err := m.BeginDispatch(context.Background(), task.TaskNo); err != nil {
		t.Fatal(err)
	}
	task, err := m.Settle(context.Background(), AIDrawSettlement{TaskNo: task.TaskNo, Status: "success", GeneratedCount: count, ResultPayload: agentDrawManifest(t, task, int(count), false)})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func agentArtifactFixtureCount(t *testing.T, db *sql.DB, what string) int {
	t.Helper()
	query := ""
	switch what {
	case "artifacts":
		query = "SELECT COUNT(*) FROM agent_artifacts"
	case "oss":
		query = "SELECT COUNT(*) FROM oss_files WHERE source_type='agent_generated'"
	case "events":
		query = "SELECT COUNT(*) FROM agent_run_events WHERE event_type='artifact.created'"
	default:
		t.Fatal("invalid artifact fixture count")
	}
	var count int
	if err := db.QueryRow(query).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestAgentArtifactMySQLAtomicRegistrationConcurrentReplayAndPrivacy(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	g := agentDrawFixtureGuard(t, db, 1)
	task := agentArtifactFixtureSuccess(t, db, g, 2)
	m := NewAgentArtifactModel(db)
	input := agentArtifactFixtureInput(g, task)
	if _, err := db.Exec("CREATE TRIGGER reject_artifact_event BEFORE INSERT ON agent_run_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture rejects event'"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.EnsureFromChild(ctx, input); err == nil {
		t.Fatal("event failure was accepted")
	}
	for _, what := range []string{"artifacts", "oss", "events"} {
		if agentArtifactFixtureCount(t, db, what) != 0 {
			t.Fatalf("event failure left partial %s", what)
		}
	}
	if _, err := db.Exec("DROP TRIGGER reject_artifact_event"); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		rows []AgentArtifactRecord
		err  error
	}
	results := make(chan outcome, 10)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); rows, err := m.EnsureFromChild(ctx, input); results <- outcome{rows, err} }()
	}
	wg.Wait()
	close(results)
	var stable []AgentArtifactRecord
	for result := range results {
		if result.err != nil || len(result.rows) != 2 {
			t.Fatalf("concurrent ensure: %+v %v", result.rows, result.err)
		}
		if stable == nil {
			stable = result.rows
		}
		for i := range result.rows {
			if result.rows[i].Artifact.ArtifactNo != stable[i].Artifact.ArtifactNo || result.rows[i].Artifact.ID != stable[i].Artifact.ID || result.rows[i].Artifact.VersionNo != 1 {
				t.Fatal("replay created alternate artifact/version")
			}
		}
	}
	for what, want := range map[string]int{"artifacts": 2, "oss": 4, "events": 2} {
		if got := agentArtifactFixtureCount(t, db, what); got != want {
			t.Fatalf("concurrent ensure %s=%d want=%d", what, got, want)
		}
	}
	var unsafe int
	if err := db.QueryRow("SELECT COUNT(*) FROM oss_files WHERE source_type='agent_generated' AND (file_url<>'' OR source_id<>1 OR task_no<>?)", task.TaskNo).Scan(&unsafe); err != nil || unsafe != 0 {
		t.Fatalf("private OSS registrations exposed URL/wrong owner: %d %v", unsafe, err)
	}
	for _, row := range stable {
		owned, err := m.GetOwned(ctx, 1, g.ConversationID, row.Artifact.ArtifactNo)
		if err != nil || owned.Metadata.PreviewFileID <= 0 || owned.Artifact.OSSFileID == nil {
			t.Fatalf("registered object mapping: %+v %v", owned, err)
		}
		if _, err := m.GetOwned(ctx, 2, g.ConversationID, row.Artifact.ArtifactNo); !errors.Is(err, ErrAgentArtifactNotFound) {
			t.Fatalf("cross-user artifact disclosure: %v", err)
		}
		summary, err := json.Marshal(row.Summary())
		if err != nil || strings.Contains(string(summary), "object_key") || strings.Contains(string(summary), "agent/results") || strings.Contains(string(summary), "sha256") {
			t.Fatalf("public event summary contains private manifest: %s %v", summary, err)
		}
	}
	if foreign, err := m.ListOwnedByRun(ctx, 2, g.RunID); err != nil || len(foreign) != 0 {
		t.Fatalf("foreign artifact list: %+v %v", foreign, err)
	}
	var distinctSeq int
	if err := db.QueryRow("SELECT COUNT(DISTINCT event_seq) FROM agent_run_events WHERE run_id=? AND event_type='artifact.created'", g.RunID).Scan(&distinctSeq); err != nil || distinctSeq != 2 {
		t.Fatalf("artifact event sequence collision: %d %v", distinctSeq, err)
	}
}

func agentArtifactRevisionGuard(t *testing.T, db *sql.DB, conversationNo, source string) AIDrawAgentGuard {
	t.Helper()
	spec := agentRunFixtureSpec(1)
	spec.Request.RequestedConversationNo = conversationNo
	spec.Request.SourceArtifactID = source
	r := agentRunFixtureCreate(t, NewAgentRunModel(db), spec)
	owner := strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := db.Exec("UPDATE agent_runs SET status='executing_tool',lease_owner=?,lease_until=CURRENT_TIMESTAMP(3)+INTERVAL 90 SECOND WHERE id=?", owner, r.Run.ID); err != nil {
		t.Fatal(err)
	}
	agentDrawFixtureConsent(t, db, r.Run.ID, nil)
	g := AIDrawAgentGuard{RunID: r.Run.ID, ConversationID: r.Run.ConversationID, LeaseOwner: owner, SourceArtifactID: source}
	return agentDrawFixtureStep(t, db, g, 1)
}

func TestAgentArtifactMySQLIndependentImageRevisionChains(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := context.Background()
	m := NewAgentArtifactModel(db)
	g := agentDrawFixtureGuard(t, db, 1)
	task := agentArtifactFixtureSuccess(t, db, g, 2)
	parents, err := m.EnsureFromChild(ctx, agentArtifactFixtureInput(g, task))
	if err != nil || len(parents) != 2 {
		t.Fatalf("create parent images: %+v %v", parents, err)
	}
	var conversationNo string
	if err := db.QueryRow("SELECT conversation_no FROM agent_conversations WHERE id=?", g.ConversationID).Scan(&conversationNo); err != nil {
		t.Fatal(err)
	}
	agentRunFixtureComplete(t, db, g.RunID)
	for i, parent := range parents {
		revisionGuard := agentArtifactRevisionGuard(t, db, conversationNo, parent.Artifact.ArtifactNo)
		child := agentArtifactFixtureSuccess(t, db, revisionGuard, 1)
		revisions, err := m.EnsureFromChild(ctx, agentArtifactFixtureInput(revisionGuard, child))
		if err != nil || len(revisions) != 1 || revisions[0].Artifact.VersionNo != 2 || revisions[0].ParentArtifactNo != parent.Artifact.ArtifactNo || revisions[0].Artifact.ParentArtifactID == nil || *revisions[0].Artifact.ParentArtifactID != parent.Artifact.ID {
			t.Fatalf("independent revision %d: %+v %v", i, revisions, err)
		}
		agentRunFixtureComplete(t, db, revisionGuard.RunID)
	}
	if agentArtifactFixtureCount(t, db, "artifacts") != 4 || agentArtifactFixtureCount(t, db, "events") != 4 || agentArtifactFixtureCount(t, db, "oss") != 8 {
		t.Fatal("revision overwrote an independent chain")
	}
	for _, parent := range parents {
		original, err := m.GetOwned(ctx, 1, g.ConversationID, parent.Artifact.ArtifactNo)
		if err != nil || original.Artifact.VersionNo != 1 || original.ParentArtifactNo != "" {
			t.Fatalf("parent changed during revision: %+v %v", original, err)
		}
	}
}

func TestAgentArtifactMySQLOwnershipAndFreshFenceRollback(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	g := agentDrawFixtureGuard(t, db, 1)
	task := agentArtifactFixtureSuccess(t, db, g, 1)
	m := NewAgentArtifactModel(db)
	input := agentArtifactFixtureInput(g, task)
	foreign := input
	foreign.UserID = 2
	if _, err := m.EnsureFromChild(ctx, foreign); !errors.Is(err, ErrAgentArtifactNotFound) {
		t.Fatalf("foreign ensure: %v", err)
	}
	stale := input
	stale.Guard.LeaseOwner = "different-owner"
	if _, err := m.EnsureFromChild(ctx, stale); !errors.Is(err, ErrAgentRunLeaseLost) {
		t.Fatalf("wrong lease wrote artifact: %v", err)
	}
	block, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer block.Rollback()
	if _, err := block.ExecContext(ctx, "UPDATE agent_conversations SET title=title WHERE id=?", g.ConversationID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE agent_runs SET lease_until=CURRENT_TIMESTAMP(3)+INTERVAL 150000 MICROSECOND WHERE id=?", g.RunID); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { _, err := m.EnsureFromChild(ctx, input); result <- err }()
	for {
		var expired bool
		if err := db.QueryRowContext(ctx, "SELECT lease_until<=CURRENT_TIMESTAMP(3) FROM agent_runs WHERE id=?", g.RunID).Scan(&expired); err != nil {
			t.Fatal(err)
		}
		if expired {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := block.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, ErrAgentRunLeaseLost) {
		t.Fatalf("lock wait revived artifact writer: %v", err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE agent_runs SET lease_until=CURRENT_TIMESTAMP(3)+INTERVAL 100000 MICROSECOND WHERE id=?", g.RunID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "CREATE TRIGGER slow_artifact BEFORE INSERT ON agent_artifacts FOR EACH ROW SET @agent_artifact_sleep=SLEEP(0.2)"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.EnsureFromChild(ctx, input); !errors.Is(err, ErrAgentRunLeaseLost) {
		t.Fatalf("late artifact commit outlived lease: %v", err)
	}
	for _, what := range []string{"artifacts", "oss", "events"} {
		if count := agentArtifactFixtureCount(t, db, what); count != 0 {
			t.Fatal(fmt.Sprintf("lease loss left %s=%d", what, count))
		}
	}
}
