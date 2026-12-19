package model

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"
)

func checkRunWake(t *testing.T, ch <-chan struct{}, want bool) {
	t.Helper()
	select {
	case <-ch:
		if !want {
			t.Fatal("unexpected wakeup")
		}
	default:
		if want {
			t.Fatal("missing committed wakeup")
		}
	}
}

func TestAgentRunEventWatchScopeAndCoalescing(t *testing.T) {
	db := new(sql.DB)
	repo := NewAgentQueryModel(db)
	no := "run_" + strings.Repeat("a", 32)
	first, removeFirst := repo.WatchRunEvents(1, no)
	defer removeFirst()
	second, removeSecond := repo.WatchRunEvents(1, no)
	defer removeSecond()
	other, removeOther := repo.WatchRunEvents(2, no)
	defer removeOther()
	notifyAgentRunEvents(new(sql.DB), 1, no)
	notifyAgentRunEvents(db, 1, "run_"+strings.Repeat("b", 32))
	checkRunWake(t, first, false)
	for i := 0; i < 100; i++ {
		notifyAgentRunEvents(db, 1, no)
	}
	checkRunWake(t, first, true)
	checkRunWake(t, first, false)
	checkRunWake(t, second, true)
	checkRunWake(t, other, false)
	removeFirst()
	notifyAgentRunEvents(db, 1, no)
	checkRunWake(t, first, false)
	checkRunWake(t, second, true)
}

func TestAgentRunEventWatchConcurrentRelease(t *testing.T) {
	db := new(sql.DB)
	repo := NewAgentQueryModel(db)
	no := "run_" + strings.Repeat("a", 32)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				_, stop := repo.WatchRunEvents(1, no)
				notifyAgentRunEvents(db, 1, no)
				stop()
				stop()
			}
		}()
	}
	wg.Wait()
	runEventWatchers.Lock()
	defer runEventWatchers.Unlock()
	for key := range runEventWatchers.byRun {
		if key.db == db {
			t.Fatal("subscriber retained after release")
		}
	}
}

func TestAgentRunEventWatchMySQLCommitOnly(t *testing.T) {
	db := agentAttachmentTestDB(t)
	ctx := context.Background()
	spec := agentRunFixtureSpec(1)
	runs := NewAgentRunModel(db)
	repo := NewAgentQueryModel(db)
	ch, release := repo.WatchRunEvents(1, spec.Run.TaskNo)
	defer release()
	sealErr := errors.New("intentional rollback")
	_, err := runs.Create(ctx, spec, func(AgentRunSeed) (string, error) { return "", sealErr })
	if err == nil {
		t.Fatal("fault injection did not abort create")
	}
	checkRunWake(t, ch, false)
	agentRunFixtureCreate(t, runs, spec)
	checkRunWake(t, ch, true)
	agentRunFixtureCreate(t, runs, spec)
	checkRunWake(t, ch, false)
	claim := agentRunFixtureClaim(t, runs)
	agentRunFixtureCheckpoint(t, runs, claim, AgentRunCheckpoint{Status: AgentRunStatusValidating})
	checkRunWake(t, ch, true)
	if _, err := runs.Cancel(ctx, 1, spec.Run.TaskNo); err != nil {
		t.Fatal(err)
	}
	checkRunWake(t, ch, true)
	if _, err := runs.Cancel(ctx, 1, spec.Run.TaskNo); err != nil {
		t.Fatal(err)
	}
	checkRunWake(t, ch, false)
}

func TestAgentRunEventWatchMySQLDeliverables(t *testing.T) {
	db := documentTestDB(t)
	ctx := context.Background()
	guard, runID := documentFixtureRun(t, db)
	var no string
	if err := db.QueryRow("SELECT task_no FROM agent_runs WHERE id=?", runID).Scan(&no); err != nil {
		t.Fatal(err)
	}
	ch, release := NewAgentQueryModel(db).WatchRunEvents(1, no)
	defer release()
	task := agentArtifactFixtureSuccess(t, db, guard, 1)
	input := agentArtifactFixtureInput(guard, task)
	doc := documentFixture(t, 'a', 1)
	doc.RunID, doc.ConversationID, doc.LeaseOwner = runID, guard.ConversationID, guard.LeaseOwner
	for _, first := range []bool{true, false} {
		if _, err := NewAgentArtifactModel(db).EnsureFromChild(ctx, input); err != nil {
			t.Fatal(err)
		}
		checkRunWake(t, ch, first)
		if _, err := NewAgentDocumentModel(db).Ensure(ctx, doc); err != nil {
			t.Fatal(err)
		}
		checkRunWake(t, ch, first)
	}
}
