package model

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestAgentImageApprovalMySQLConsentExpiryCancellationAndPriceFence(t *testing.T) {
	ctx := context.Background()
	db := agentDrawTestDB(t, true)
	runs := NewAgentRunModel(db)
	store := NewAIDrawStore(db)
	mustExec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec("UPDATE ai_pricing SET stones=7 WHERE scene='ai_draw_single'")
	quoteRun := func() (*AgentRunRecord, *AgentIntentRecord) {
		t.Helper()
		spec := agentRunFixtureSpec(1)
		row := agentRunFixtureCreate(t, runs, spec)
		count := int64(2)
		intent := &AgentIntentRecord{Version: 1, Decision: "execute", Plan: AgentIntentPlan{Action: "generate", Workflow: "image", Scope: "selected", Target: "保留院落", ExpectedOutput: "image", ExpectedCount: &count}}
		intent.ImageQuote = NewAgentImageQuote(1, row.Run.TaskNo, intent.Plan, 7)
		claim := agentRunFixtureClaim(t, runs)
		agentRunFixtureCheckpoint(t, runs, claim, AgentRunCheckpoint{Status: AgentRunStatusValidating})
		agentRunFixtureCheckpoint(t, runs, claim, AgentRunCheckpoint{Status: AgentRunStatusPreparingFiles})
		agentRunFixtureCheckpoint(t, runs, claim, AgentRunCheckpoint{Status: AgentRunStatusUnderstanding})
		wait := agentRunFixtureCheckpoint(t, runs, claim, AgentRunCheckpoint{Status: AgentRunStatusRetryWaiting, Stage: "understand_requirements",
			ErrorCode: AgentImageConfirmationRequired, Release: true, RetryAfter: time.Minute, Intent: intent})
		if next, err := runs.Claim(ctx, time.Minute); err != nil || next != nil {
			t.Fatal("waiting for consent is not a worker retry", err)
		}
		return wait, intent
	}
	checkHistory := func(no string, pending bool) {
		t.Helper()
		history := NewAgentQueryModel(db)
		list, err := history.ListOwnedConversations(ctx, 1, "", 1)
		if err != nil || len(list.Items) != 1 || list.Items[0].LastRunTaskNo != no || list.Items[0].ImageConfirmationPending != pending {
			t.Fatalf("list confirmation pending=%v err=%v", pending, err)
		}
		detail, err := history.OwnedConversationDetail(ctx, 1, list.Items[0].ConversationNo, "", 1)
		if err != nil || detail.Conversation.ImageConfirmationPending != pending {
			t.Fatalf("detail confirmation pending=%v err=%v", pending, err)
		}
	}
	t.Run("cancel_or_expire", func(t *testing.T) {
		for _, cancel := range []bool{true, false} {
			row, intent := quoteRun()
			checkHistory(row.Run.TaskNo, true)
			if cancel {
				if _, err := runs.Cancel(ctx, 1, row.Run.TaskNo); err != nil {
					t.Fatal(err)
				}
			} else {
				mustExec("UPDATE agent_runs SET next_retry_at=CURRENT_TIMESTAMP(3)-INTERVAL 1 SECOND WHERE id=?", row.Run.ID)
			}
			if _, err := runs.ConfirmImages(ctx, 1, row.Run.TaskNo, *intent.ImageQuote); !errors.Is(err, ErrAgentImageConfirmation) {
				t.Fatal("accepted stale quote", err)
			}
			checkHistory(row.Run.TaskNo, false)
			claim := agentRunFixtureClaim(t, runs)
			final := AgentRunStatusFailed
			if cancel {
				final = AgentRunStatusCancelled
			}
			agentRunFixtureCheckpoint(t, runs, claim, AgentRunCheckpoint{Status: final})
			if next, err := runs.Claim(ctx, time.Minute); err != nil || next != nil {
				t.Fatal("restarted terminal run", err)
			}
		}
	})
	row, intent := quoteRun()
	q := *intent.ImageQuote
	if q.Matches(2, row.Run.TaskNo, intent) || q.Matches(1, "run_other", intent) {
		t.Fatal("quote escaped original user/task")
	}
	mustExec("UPDATE users SET stones=13 WHERE id=1")
	if _, err := runs.ConfirmImages(ctx, 1, row.Run.TaskNo, q); !errors.Is(err, ErrInsufficientStones) {
		t.Fatal("accepted insufficient balance", err)
	}
	if next, err := runs.Claim(ctx, time.Minute); err != nil || next != nil {
		t.Fatal("resumed without balance", err)
	}
	mustExec("UPDATE users SET stones=100 WHERE id=1")
	errs := make(chan error, 8)
	for i := 0; i < cap(errs); i++ {
		go func() { _, err := runs.ConfirmImages(ctx, 1, row.Run.TaskNo, q); errs <- err }()
	}
	success := 0
	for i := 0; i < cap(errs); i++ {
		if err := <-errs; err == nil {
			success++
		} else if !errors.Is(err, ErrAgentImageConfirmation) {
			t.Fatal(err)
		}
	}
	if success != 1 || agentDrawBalance(t, db, 1) != 100 {
		t.Fatal("approval is one-shot and must not debit", success)
	}
	claim := agentRunFixtureClaim(t, runs)
	checkHistory(row.Run.TaskNo, false)
	guard := agentDrawFixtureStep(t, db, AIDrawAgentGuard{RunID: row.Run.ID, ConversationID: row.Run.ConversationID, LeaseOwner: claim.Run.LeaseOwner}, 1)
	mustExec("UPDATE agent_runs SET status='executing_tool' WHERE id=?", row.Run.ID)
	create := func() error {
		_, err := store.Create(ctx, agentDrawFixtureInput(guard), agentDrawFreeze(1))
		return err
	}
	mustExec("UPDATE agent_messages SET content_json=JSON_REMOVE(content_json,'$.image_approval') WHERE role='user' AND run_id=?", row.Run.ID)
	if err := create(); !errors.Is(err, ErrAgentImageConfirmation) {
		t.Fatal("missing approval bypassed debit fence", err)
	}
	accepted, _ := json.Marshal(q)
	mustExec("UPDATE agent_messages SET content_json=JSON_SET(content_json,'$.image_approval',CAST(? AS JSON)) WHERE role='user' AND run_id=?", string(accepted), row.Run.ID)
	mustExec("UPDATE ai_pricing SET stones=8 WHERE scene='ai_draw_single'")
	if err := create(); !errors.Is(err, ErrAgentImageConfirmation) {
		t.Fatal("price increase escaped cap", err)
	}
	mustExec("UPDATE ai_pricing SET stones=7 WHERE scene='ai_draw_single'")
	changed := *intent
	changed.Plan.Target = "重新设计"
	raw, _ := json.Marshal(changed)
	mustExec("UPDATE agent_runs SET design_brief_json=? WHERE id=?", string(raw), row.Run.ID)
	if err := create(); !errors.Is(err, ErrAgentImageConfirmation) {
		t.Fatal("honoured stale approval after plan change", err)
	}
	mustExec("UPDATE agent_runs SET design_brief_json=? WHERE id=?", row.Run.DesignBriefJSON, row.Run.ID)
	if agentDrawCount(t, db, "ai_tasks") != 0 || agentDrawBalance(t, db, 1) != 100 {
		t.Fatal("invalid quote moved funds")
	}
	if err := create(); err != nil {
		t.Fatal(err)
	}
	mustExec("UPDATE ai_pricing SET stones=99 WHERE scene='ai_draw_single'")
	if err := create(); err != nil {
		t.Fatal("old child must reconcile despite current price", err)
	}
	if agentDrawCount(t, db, "ai_tasks") != 1 || agentDrawBalance(t, db, 1) != 93 {
		t.Fatal("duplicate charge")
	}
}

func TestAgentImageApprovalMySQLManagedDesignRetainsOwnQuote(t *testing.T) {
	db := agentDrawTestDB(t, true)
	g := agentDrawFixtureGuard(t, db, 1)
	store := NewAIDrawStore(db)
	ctx := context.Background()
	count := int64(1)
	plan := AgentIntentPlan{Domain: "architecture", Action: "generate", Workflow: "room_render", Scope: "selected", ExpectedOutput: "image", ExpectedCount: &count}
	brief, err := agentRunIntentJSON(&AgentIntentRecord{Version: 1, Decision: "execute", Plan: plan})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE agent_runs SET design_brief_json=? WHERE id=?", brief, g.RunID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE agent_messages SET content_json=JSON_REMOVE(content_json,'$.image_approval') WHERE role='user' AND run_id=?", g.RunID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(ctx, agentDrawFixtureInput(g), agentDrawFreeze(1)); !errors.Is(err, ErrAgentImageConfirmation) {
		t.Fatalf("unclaimed target accepted: %v", err)
	}
	var price int64
	if err := db.QueryRow("SELECT stones FROM ai_pricing WHERE scene='ai_draw_single'").Scan(&price); err != nil {
		t.Fatal(err)
	}
	g.ExpectedUnitStones = &price
	if _, err := store.Create(ctx, agentDrawFixtureInput(g), agentDrawFreeze(2)); !errors.Is(err, ErrAIDrawQuota) {
		t.Fatalf("managed plan quota lost: %v", err)
	}
	if _, err := store.Create(ctx, agentDrawFixtureInput(g), agentDrawFreeze(1)); err != nil {
		t.Fatalf("managed target with its own frozen price rejected: %v", err)
	}
	if agentDrawBalance(t, db, 1) != 1000-price || agentDrawCount(t, db, "ai_tasks") != 1 {
		t.Fatal("managed target charged more than once")
	}
}

func TestAgentImageApprovalMySQLPreUpgradeChildReplaysWithoutNewDebit(t *testing.T) {
	db := agentDrawTestDB(t, true)
	store := NewAIDrawStore(db)
	g := agentDrawFixtureGuard(t, db, 1)
	original := agentDrawFixtureCreate(t, store, g, 1)
	balance := agentDrawBalance(t, db, 1)
	// Mirror an already-charged run from before image_quote and image_approval.
	if _, err := db.Exec("UPDATE agent_runs SET design_brief_json=JSON_REMOVE(design_brief_json,'$.image_quote') WHERE id=?", g.RunID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE agent_messages SET content_json=JSON_REMOVE(content_json,'$.image_approval') WHERE role='user' AND run_id=?", g.RunID); err != nil {
		t.Fatal(err)
	}
	again := agentDrawFixtureCreate(t, store, g, 1)
	if !again.Reused || again.TaskNo != original.TaskNo || again.ChargedStones != original.ChargedStones {
		t.Fatal("lost the pre-upgrade child")
	}
	next := agentDrawFixtureStep(t, db, g, 2)
	// Even a managed revision's frozen unit price is not ordinary image consent.
	next.ExpectedUnitStones = &original.ChargedStones
	if _, err := store.Create(context.Background(), agentDrawFixtureInput(next), agentDrawFreeze(1)); !errors.Is(err, ErrAgentImageConfirmation) {
		t.Fatalf("unapproved child on old run: %v", err)
	}
	if agentDrawBalance(t, db, 1) != balance || agentDrawCount(t, db, "ai_tasks") != 1 || agentDrawCount(t, db, "stone_records") != 1 {
		t.Fatal("unexpected new charge")
	}
}

func TestAgentImageApprovalMySQLRelease125DebitFences(t *testing.T) {
	db := agentDrawTestDB(t, true)
	store := NewAIDrawStore(db)
	g := agentDrawFixtureGuard(t, db, 1)
	run := func(n int64) error {
		_, err := store.Create(context.Background(), agentDrawFixtureInput(g), agentDrawFreeze(n))
		return err
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	mark := func(release string) {
		exec("UPDATE agent_messages SET content_json=JSON_SET(JSON_REMOVE(content_json,'$.image_approval'),'$.direct_image_release',?) WHERE role='user' AND run_id=?", release, g.RunID)
	}
	exec("UPDATE ai_pricing SET stones=7 WHERE scene='ai_draw_single'")
	for _, release := range []string{"", "wx94fdc48861913ede/0", "wx94fdc48861913ede/22", "8.0.125"} {
		mark(release)
		if err := run(1); !errors.Is(err, ErrAgentImageConfirmation) {
			t.Fatal("unrecognized client gained direct debit", err)
		}
	}
	mark("wx94fdc48861913ede/21")
	exec("UPDATE ai_pricing SET stones=101 WHERE scene='ai_draw_single'")
	if err := run(1); !errors.Is(err, ErrAgentImageConfirmation) {
		t.Fatal("accepted a price increase above the quote", err)
	}
	exec("UPDATE ai_pricing SET stones=7 WHERE scene='ai_draw_single'")
	exec("UPDATE users SET stones=6 WHERE id=1")
	if err := run(1); !errors.Is(err, ErrInsufficientStones) {
		t.Fatal("accepted insufficient balance", err)
	}
	if agentDrawCount(t, db, "ai_tasks") != 0 || agentDrawBalance(t, db, 1) != 6 {
		t.Fatal("failed validation charged money")
	}
	exec("UPDATE users SET stones=100 WHERE id=1")
	done := make(chan error, 8)
	for i := 0; i < cap(done); i++ {
		go func() { done <- run(3) }()
	}
	for i := 0; i < cap(done); i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	g = agentDrawFixtureStep(t, db, g, 2)
	if err := run(1); !errors.Is(err, ErrAIDrawQuota) {
		t.Fatal("exceeded frozen image count", err)
	}
	if agentDrawCount(t, db, "ai_tasks") != 1 || agentDrawBalance(t, db, 1) != 79 {
		t.Fatal("duplicate debit or child")
	}
}
