package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"service/model"
)

func TestLegacyImageConfirmationMySQL(t *testing.T) {
	ctx := context.Background()
	db, repo, cipher, _, original := runMySQLV2Fixture(t, nil)
	// A confirmation must never need the planner, start a new run, or debit.
	service := NewRunService(repo, nil, cipher, nil)
	mustExec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec("ALTER TABLE users ADD stones BIGINT NOT NULL DEFAULT 13")
	count := int64(2)
	intent := &model.AgentIntentRecord{Version: 1, Decision: "execute", Plan: model.AgentIntentPlan{Action: "generate", Workflow: "image", Scope: "selected", Target: "保留院落", ExpectedOutput: "image", ExpectedCount: &count}}
	intent.ImageQuote = model.NewAgentImageQuote(1, original.TaskNo, intent.Plan, 7)
	raw, err := json.Marshal(intent)
	if err != nil {
		t.Fatal(err)
	}
	mustExec("UPDATE agent_runs SET status='retry_waiting',current_stage='understand_requirements',error_code=?,next_retry_at=NOW(3)+INTERVAL 15 MINUTE,design_brief_json=? WHERE task_no=?", model.AgentImageConfirmationRequired, string(raw), original.TaskNo)
	in := CreateRunInput{ClientRequestID: "legacy_test_123", ModelCode: "design_pro", Prompt: LegacyImageConfirmationText(1, original.TaskNo, intent)}
	if in.Prompt == "" {
		t.Fatal("no quote")
	}
	for _, prompt := range []string{"确认", strings.Replace(in.Prompt, "14 灵石", "1 灵石", 1), in.Prompt + "再来一张", in.Prompt[:len(in.Prompt)-1]} {
		edited := in
		edited.Prompt = prompt
		if _, err := service.Create(ctx, 1, edited); err == nil {
			t.Fatal("accepted a partial or changed consent")
		}
	}
	flattened := in
	flattened.Prompt = strings.ReplaceAll(in.Prompt, "\n", " ")
	if _, err := service.Create(ctx, 1, flattened); !errors.Is(err, model.ErrAgentImageConfirmation) {
		t.Fatal("malformed form must not start a new assistant run", err)
	}
	withFile := in
	withFile.AttachmentIDs = []string{"att_" + strings.Repeat("a", 32)}
	if _, err := service.Create(ctx, 1, withFile); !errors.Is(err, model.ErrAgentRunInvalid) {
		t.Fatal("attachment did not block confirmation", err)
	}
	if _, err := service.Create(ctx, 2, in); !errors.Is(err, model.ErrAgentRunNotFound) {
		t.Fatal("wrong owner", err)
	}
	if _, err := service.Create(ctx, 1, in); !errors.Is(err, model.ErrInsufficientStones) {
		t.Fatal("insufficient funds", err)
	}
	mustExec("UPDATE users SET stones=14 WHERE id=1")
	mustExec("UPDATE agent_runs SET next_retry_at=NOW(3)-INTERVAL 1 SECOND")
	if _, err := service.Create(ctx, 1, in); !errors.Is(err, model.ErrAgentImageConfirmation) {
		t.Fatal("expired quote", err)
	}
	mustExec("UPDATE agent_runs SET next_retry_at=NOW(3)+INTERVAL 15 MINUTE")
	for i := 0; i < 3; i++ {
		if i == 2 {
			in.ClientRequestID = "legacy_retry_123"
		}
		got, err := service.Create(ctx, 1, in)
		if err != nil || got.TaskNo != original.TaskNo || got.ConversationID != original.ConversationID || got.Status != model.AgentRunStatusUnderstanding || got.Reused != (i > 0) {
			t.Fatalf("receipt %d: %+v %v", i, got, err)
		}
	}
	row, err := repo.Find(ctx, 1, original.TaskNo)
	if err != nil || row.Request.ImageApproval == nil || *row.Request.ImageApproval != *intent.ImageQuote {
		t.Fatal("original consent missing", err)
	}
	var n, balance int
	if err = db.QueryRow("SELECT (SELECT COUNT(*) FROM agent_runs),stones FROM users WHERE id=1").Scan(&n, &balance); err != nil || n != 1 || balance != 14 {
		t.Fatal("extra task or debit", n, balance, err)
	}
}

func TestLegacyImageConfirmationDoesNotCaptureOrdinaryQuestions(t *testing.T) {
	for _, prompt := range []string{"请解释绘图确认编号：这几个字", "【绘图确认单】是什么？", "确认"} {
		s, repo, _, _, _ := newRunServiceFixture(t)
		in := runServiceInputFixture()
		in.Prompt = prompt
		if _, err := s.Create(context.Background(), 41, in); err != nil || repo.createCalls != 1 {
			t.Errorf("ordinary message %q was intercepted: %v", prompt, err)
		}
	}
}
