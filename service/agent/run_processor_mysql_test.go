package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"service/model"
)

// These tests deliberately use the real repository and usage recorder. A fake
// queue cannot catch disagreements about cancellation flags or legal states.
func runProcessorMySQLDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("AGENT_MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable AGENT_MYSQL_TEST_DSN")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal("invalid Agent fixture DSN")
	}
	host, _, addrErr := net.SplitHostPort(cfg.Addr)
	if addrErr != nil || cfg.Net != "tcp" || host != "127.0.0.1" || !strings.HasPrefix(cfg.DBName, "jdlg_agent_test") {
		t.Fatal("unsafe Agent fixture DSN")
	}
	adminCfg := cfg.Clone()
	adminCfg.DBName = ""
	admin, err := sql.Open("mysql", adminCfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	schema := "jdlg_agent_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err = admin.ExecContext(ctx, "CREATE DATABASE `"+schema+"` CHARACTER SET utf8mb4"); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, err := admin.ExecContext(cleanup, "DROP DATABASE `"+schema+"`"); err != nil {
			t.Error(err)
		}
		admin.Close()
	})
	cfg.DBName, cfg.ParseTime = schema, true
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ddl, err := os.ReadFile("../sql/agent_assistant_v1_up.sql")
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(string(ddl), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			lines = append(lines, line)
		}
	}
	// Fixed checked-in DDL has no quoted semicolons or procedural blocks.
	for _, statement := range strings.Split(strings.Join(lines, "\n"), ";") {
		if strings.TrimSpace(statement) != "" {
			if _, err = db.ExecContext(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err = db.ExecContext(ctx, "CREATE TABLE users(id BIGINT UNSIGNED PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "INSERT INTO users(id) VALUES(1),(2)"); err != nil {
		t.Fatal(err)
	}
	return db
}

// applyAgentMigrationFile runs a checked-in Agent migration the way production
// does: comments dropped, split on semicolons, PREPARE/EXECUTE on one connection.
func applyAgentMigrationFile(t *testing.T, ctx context.Context, db *sql.DB, name string) {
	t.Helper()
	raw, err := os.ReadFile("../sql/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			lines = append(lines, line)
		}
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, statement := range strings.Split(strings.Join(lines, "\n"), ";") {
		if strings.TrimSpace(statement) != "" {
			if _, err := conn.ExecContext(ctx, statement); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
	}
}

type runMySQLResponder func(context.Context, ResponsesRequest, func(string) error) (*ResponsesResult, error)

func (f runMySQLResponder) Respond(ctx context.Context, request ResponsesRequest, delta func(string) error) (*ResponsesResult, error) {
	return f(ctx, request, delta)
}

type runMySQLUsage func(context.Context, *model.AgentModelUsage) error

func (f runMySQLUsage) Record(ctx context.Context, usage *model.AgentModelUsage) error {
	return f(ctx, usage)
}

type runMySQLTool struct {
	testToolSteps
	advance func(context.Context, ToolInvocation) (ToolOutcome, error)
}

func (f *runMySQLTool) Definitions() []ToolDefinition { return []ToolDefinition{responsesTestTool()} }
func (f *runMySQLTool) Advance(ctx context.Context, call ToolInvocation) (ToolOutcome, error) {
	return f.advance(ctx, call)
}

func runMySQLFixture(t *testing.T, tools ToolRuntime) (*sql.DB, *model.AgentRunModel, *RunContextCipher, *RunProcessor, RunReceipt) {
	t.Helper()
	db, repo, cipher, worker, receipt := runMySQLV2Fixture(t, tools)
	record, err := repo.Find(context.Background(), 1, receipt.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	state, err := cipher.Open(*record)
	if err != nil {
		t.Fatal(err)
	}
	// These established recovery scenarios represent already persisted V1 runs.
	// Keep their pre-planning checkpoints explicit; new Create behavior is covered
	// by the V2 lifecycle and planning-usage recovery cases below.
	state.Version, state.RequestPurpose, state.Intent = 1, "", nil
	sealed, err := cipher.Seal(*record, state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE agent_runs SET context_ciphertext=? WHERE id=?", sealed, record.Run.ID); err != nil {
		t.Fatal(err)
	}
	return db, repo, cipher, worker, receipt
}

func runMySQLV2Fixture(t *testing.T, tools ToolRuntime) (*sql.DB, *model.AgentRunModel, *RunContextCipher, *RunProcessor, RunReceipt) {
	t.Helper()
	db := runProcessorMySQLDB(t)
	repo := model.NewAgentRunModel(db)
	cipher, _, _ := runCipherFixture(t)
	catalog, fixture := agentCatalogTestService()
	fixture.entries[0].InputPricePerMillion = 1000000
	fixture.entries[0].CachedInputPricePerMillion = 200000
	fixture.entries[0].OutputPricePerMillion = 4000000
	service := NewRunService(repo, catalog, cipher, tools)
	receipt, err := service.Create(context.Background(), 1, CreateRunInput{ClientRequestID: "mysql_" + strings.ReplaceAll(uuid.NewString(), "-", ""), ModelCode: "design_pro", Prompt: "帮我分析现代中式别墅方案"})
	if err != nil {
		t.Fatal(err)
	}
	worker := NewRunProcessor(repo, catalog, nil, cipher, model.NewAgentUsageModel(db), tools)
	return db, repo, cipher, worker, receipt
}

func runMySQLResult(text string) *ResponsesResult {
	return &ResponsesResult{ResponseID: "resp_fixture", Text: text, Status: "completed", OutputItems: []json.RawMessage{json.RawMessage(`{"id":"msg_fixture","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"方案完成","annotations":[]}]}`)}, Usage: ResponsesUsage{State: "valid", InputTokens: 100, CachedInputTokens: 5, OutputTokens: 20, TotalTokens: 120}}
}

func runMySQLIntentResult(t *testing.T, text string) *ResponsesResult {
	t.Helper()
	result := runMySQLResult(text)
	result.ResponseID = "resp_mysql_intent"
	output, err := json.Marshal(map[string]any{"id": "mysql-private-intent-output", "type": "message", "role": "assistant", "status": "completed",
		"content": []any{map[string]any{"type": "output_text", "text": text, "annotations": []any{}}}})
	if err != nil {
		t.Fatal(err)
	}
	result.OutputItems = []json.RawMessage{output}
	return result
}

func TestAgentRunProcessorMySQLV2PlanningAnalysisLifecycle(t *testing.T) {
	db, repo, cipher, worker, receipt := runMySQLV2Fixture(t, nil)
	created, err := repo.Find(context.Background(), 1, receipt.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	state, err := cipher.Open(*created)
	if err != nil || state.Version != 2 || state.RequestPurpose != runPurposePlanning || state.Intent != nil {
		t.Fatal("Create did not persist a new planning run", err)
	}
	planning := acceptanceIntentReply(t, "analyze", nil, "", 0).text
	var calls atomic.Int32
	worker.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
		return runMySQLResponder(func(_ context.Context, request ResponsesRequest, delta func(string) error) (*ResponsesResult, error) {
			switch calls.Add(1) {
			case 1:
				if !request.IntentFormat || len(request.Tools) != 0 {
					t.Fatal("first request was not a tool-free structured planner")
				}
				if delta != nil {
					if err := delta(planning); err != nil {
						return nil, err
					}
				}
				return runMySQLIntentResult(t, planning), nil
			case 2:
				if request.IntentFormat || len(request.Tools) != 0 {
					t.Fatal("analysis execution exposed a drawing tool or retained planner format")
				}
				input, _ := json.Marshal(request.InputItems)
				if strings.Contains(string(input), "mysql-private-intent-output") {
					t.Fatal("planning output entered execution replay")
				}
				if err := delta("方案完成"); err != nil {
					return nil, err
				}
				return runMySQLResult("方案完成"), nil
			default:
				t.Fatal("unexpected extra planning or execution request")
				return nil, nil
			}
		}), nil
	}
	if claimed, err := worker.RunOnce(context.Background()); err != nil || !claimed {
		t.Fatalf("V2 lifecycle: claimed=%v err=%v", claimed, err)
	}
	assertRunMySQLV2AnalysisComplete(t, db, repo, receipt)
	if calls.Load() != 2 {
		t.Fatalf("planning/execution request count: %d", calls.Load())
	}
	if claimed, err := worker.RunOnce(context.Background()); err != nil || claimed || calls.Load() != 2 {
		t.Fatal("completed V2 run issued another request", err)
	}
}

func TestAgentRunProcessorMySQLV2PlanningUsageCommitRecovery(t *testing.T) {
	db, repo, cipher, worker, receipt := runMySQLV2Fixture(t, nil)
	planning := acceptanceIntentReply(t, "analyze", nil, "", 0).text
	var planningCalls, executionCalls, usageWrites atomic.Int32
	factory := func(ResponsesConnection) (RunResponder, error) {
		return runMySQLResponder(func(_ context.Context, request ResponsesRequest, delta func(string) error) (*ResponsesResult, error) {
			if request.IntentFormat {
				if planningCalls.Add(1) != 1 || len(request.Tools) != 0 {
					t.Fatal("planning request repeated or exposed a tool")
				}
				if delta != nil {
					if err := delta(planning); err != nil {
						return nil, err
					}
				}
				return runMySQLIntentResult(t, planning), nil
			}
			if executionCalls.Add(1) != 1 || len(request.Tools) != 0 {
				t.Fatal("recovered analysis issued extra calls or exposed a tool")
			}
			input, _ := json.Marshal(request.InputItems)
			if strings.Contains(string(input), "mysql-private-intent-output") {
				t.Fatal("recovered planning output entered execution replay")
			}
			if err := delta("方案完成"); err != nil {
				return nil, err
			}
			return runMySQLResult("方案完成"), nil
		}), nil
	}
	worker.ResponderFactory = factory
	recorder := model.NewAgentUsageModel(db)
	worker.usage = runMySQLUsage(func(ctx context.Context, usage *model.AgentModelUsage) error {
		if err := recorder.Record(ctx, usage); err != nil {
			return err
		}
		if usageWrites.Add(1) == 1 {
			return errors.New("injected lost planner usage commit reply")
		}
		return nil
	})
	if claimed, err := worker.RunOnce(context.Background()); err != nil || !claimed {
		t.Fatalf("planning usage checkpoint: claimed=%v err=%v", claimed, err)
	}
	parked, err := repo.Find(context.Background(), 1, receipt.TaskNo)
	if err != nil || parked.Run.Status != model.AgentRunStatusRetryWaiting || planningCalls.Load() != 1 || executionCalls.Load() != 0 {
		t.Fatal("lost planner usage reply did not park before execution", err)
	}
	state, err := cipher.Open(*parked)
	if err != nil || state.Version != 2 || state.RequestPurpose != runPurposePlanning || state.Phase != RunPhaseUsagePending ||
		state.Pending == nil || state.Pending.Text != planning || state.VisibleText != "" || len(state.Replay) != 0 {
		t.Fatal("planner checkpoint lost its private pending response", err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM agent_model_usage WHERE run_id=?", parked.Run.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("planning usage was not committed exactly once: count=%d err=%v", count, err)
	}
	if _, err := db.Exec("UPDATE agent_runs SET next_retry_at=NULL WHERE id=?", parked.Run.ID); err != nil {
		t.Fatal(err)
	}
	// A fresh processor resumes the committed response and usage, without a new
	// planner request. Only the subsequent text-analysis request is sent.
	restarted := NewRunProcessor(repo, worker.catalog, nil, cipher, recorder, nil)
	restarted.ResponderFactory = factory
	if claimed, err := restarted.RunOnce(context.Background()); err != nil || !claimed {
		t.Fatalf("planning usage recovery: claimed=%v err=%v", claimed, err)
	}
	assertRunMySQLV2AnalysisComplete(t, db, repo, receipt)
	if planningCalls.Load() != 1 || executionCalls.Load() != 1 {
		t.Fatalf("recovery dispatch counts: planner=%d execution=%d", planningCalls.Load(), executionCalls.Load())
	}
}

func assertRunMySQLV2AnalysisComplete(t *testing.T, db *sql.DB, repo *model.AgentRunModel, receipt RunReceipt) {
	t.Helper()
	r, err := repo.Find(context.Background(), 1, receipt.TaskNo)
	if err != nil || r.Run.Status != model.AgentRunStatusCompleted || r.Run.ContextCiphertext != "" || r.Run.LeaseOwner != "" ||
		r.Run.InputTokens != 200 || r.Run.OutputTokens != 40 || r.Run.EstimatedCostMicroUSD != 352 {
		t.Fatal("V2 analysis did not finish with both model requests accounted", err)
	}
	intent, err := model.ParseAgentIntentRecord(r.Run.DesignBriefJSON)
	if err != nil || intent.Decision != "answer" || intent.Plan.Action != "analyze" || !intent.Plan.AnalysisOnly {
		t.Fatal("validated analysis intent was not persisted", err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM agent_model_usage WHERE run_id=? AND request_status='success' AND estimated_cost_microusd=176", r.Run.ID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("V2 usage duplicated or lost: count=%d err=%v", count, err)
	}
	var visible, replay string
	if err := db.QueryRow("SELECT content_text FROM agent_messages WHERE run_id=? AND role='assistant'", r.Run.ID).Scan(&visible); err != nil || visible != "方案完成" {
		t.Fatalf("planning JSON leaked into the visible answer: %q err=%v", visible, err)
	}
	if err := db.QueryRow(`SELECT COALESCE(GROUP_CONCAT(JSON_UNQUOTE(JSON_EXTRACT(payload_json,'$.delta')) ORDER BY event_seq SEPARATOR ''),'') FROM agent_run_events WHERE run_id=? AND event_type='message.delta'`, r.Run.ID).Scan(&replay); err != nil || replay != visible {
		t.Fatalf("planning JSON leaked into message event replay: %q err=%v", replay, err)
	}
}

func TestAgentRunProcessorMySQLTextLifecycle(t *testing.T) {
	db, repo, _, worker, receipt := runMySQLFixture(t, nil)
	var calls atomic.Int32
	worker.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
		return runMySQLResponder(func(ctx context.Context, request ResponsesRequest, delta func(string) error) (*ResponsesResult, error) {
			calls.Add(1)
			if ctx.Err() != nil || request.ModelID != "actual-model-id" || len(request.InputItems) == 0 || request.Instructions == "" || len(request.Tools) != 0 {
				t.Error("invalid provider request or an unintended cancellation")
			}
			if err := delta("方案完成"); err != nil {
				return nil, err
			}
			return runMySQLResult("方案完成"), nil
		}), nil
	}
	if claimed, err := worker.RunOnce(context.Background()); err != nil || !claimed {
		t.Fatalf("lifecycle: claimed=%v err=%v", claimed, err)
	}
	r, err := repo.Find(context.Background(), 1, receipt.TaskNo)
	if err != nil || r.Run.Status != model.AgentRunStatusCompleted || r.Run.ContextCiphertext != "" || r.Run.LeaseOwner != "" || r.Run.InputTokens != 100 || r.Run.OutputTokens != 20 || r.Run.EstimatedCostMicroUSD != 176 || calls.Load() != 1 {
		t.Fatalf("terminal record: %+v calls=%d err=%v", r, calls.Load(), err)
	}
	var message string
	var count int
	if err := db.QueryRow("SELECT content_text FROM agent_messages WHERE run_id=? AND role='assistant'", r.Run.ID).Scan(&message); err != nil || message != "方案完成" {
		t.Fatalf("visible answer: %q %v", message, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM agent_run_steps WHERE run_id=? AND status='completed'", r.Run.ID).Scan(&count); err != nil || count != 3 {
		t.Fatalf("standard steps: %d %v", count, err)
	}
	if claimed, err := worker.RunOnce(context.Background()); err != nil || claimed || calls.Load() != 1 {
		t.Fatal("terminal run was re-executed", err)
	}
}

func runMySQLPersistRecovery(t *testing.T, db *sql.DB, repo *model.AgentRunModel, cipher *RunContextCipher, mutate func(*RunExecutionContext, model.AgentRunRecord)) {
	t.Helper()
	ctx := context.Background()
	claim, err := repo.Claim(ctx, time.Minute)
	if err != nil || claim == nil {
		t.Fatal("claim for recovery fixture", err)
	}
	state, err := cipher.Open(claim.AgentRunRecord)
	if err != nil {
		t.Fatal(err)
	}
	mutate(state, claim.AgentRunRecord)
	sealed, err := cipher.Seal(claim.AgentRunRecord, state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.Checkpoint(ctx, claim.Run.ID, claim.Run.LeaseOwner, model.AgentRunCheckpoint{Status: model.AgentRunStatusRetryWaiting, Stage: "understand_requirements", ContextCiphertext: sealed, Release: true, RetryAfter: time.Second}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE agent_runs SET next_retry_at=NULL WHERE id=?", claim.Run.ID); err != nil {
		t.Fatal(err)
	}
}

func TestAgentRunProcessorMySQLInflightRecoveryNeverResends(t *testing.T) {
	db, repo, cipher, worker, receipt := runMySQLFixture(t, nil)
	runMySQLPersistRecovery(t, db, repo, cipher, func(state *RunExecutionContext, _ model.AgentRunRecord) {
		state.Phase, state.RequestSeq = RunPhaseModelInflight, 1
	})
	worker.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
		t.Fatal("uncertain provider request was automatically resent")
		return nil, nil
	}
	if claimed, err := worker.RunOnce(context.Background()); err != nil || !claimed {
		t.Fatalf("recovery: %v %v", claimed, err)
	}
	r, err := repo.Find(context.Background(), 1, receipt.TaskNo)
	if err != nil || r.Run.Status != model.AgentRunStatusFailed || r.Run.ErrorCode != "provider_outcome_unknown" || r.Run.EstimatedCostMicroUSD != 0 {
		t.Fatalf("uncertain outcome: %+v %v", r, err)
	}
	var status string
	var count int
	if err := db.QueryRow("SELECT COUNT(*),MAX(request_status) FROM agent_model_usage WHERE run_id=?", r.Run.ID).Scan(&count, &status); err != nil || count != 1 || status != "usage_unknown" {
		t.Fatalf("unknown usage not persisted: %d %s %v", count, status, err)
	}
}

func TestAgentRunProcessorMySQLSecondRecoveryPreservesVisibleText(t *testing.T) {
	db, repo, cipher, worker, receipt := runMySQLFixture(t, nil)
	const partial = "已读取资料，正在分析建筑方案。"
	runMySQLPersistRecovery(t, db, repo, cipher, func(state *RunExecutionContext, record model.AgentRunRecord) {
		state.Phase, state.RequestSeq = RunPhaseModelInflight, 1
		// Stream deltas commit independently of the pre-request encrypted blob.
		if _, err := repo.Checkpoint(context.Background(), record.Run.ID, record.Run.LeaseOwner, model.AgentRunCheckpoint{Status: model.AgentRunStatusValidating, Stage: "read_files", MessageDelta: partial}); err != nil {
			t.Fatal(err)
		}
	})
	var writes atomic.Int32
	recorder := model.NewAgentUsageModel(db)
	worker.usage = runMySQLUsage(func(ctx context.Context, usage *model.AgentModelUsage) error {
		if writes.Add(1) == 1 {
			return errors.New("fixture usage persistence temporarily unavailable")
		}
		return recorder.Record(ctx, usage)
	})
	worker.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
		t.Fatal("uncertain request replayed during second recovery")
		return nil, nil
	}
	if claimed, err := worker.RunOnce(context.Background()); err != nil || !claimed {
		t.Fatalf("first recovery: %v %v", claimed, err)
	}
	r, err := repo.Find(context.Background(), 1, receipt.TaskNo)
	if err != nil || r.Run.Status != model.AgentRunStatusRetryWaiting {
		t.Fatalf("usage failure not parked: %+v %v", r, err)
	}
	if _, err := db.Exec("UPDATE agent_runs SET next_retry_at=NULL WHERE id=?", r.Run.ID); err != nil {
		t.Fatal(err)
	}
	if claimed, err := worker.RunOnce(context.Background()); err != nil || !claimed {
		t.Fatalf("second recovery: %v %v", claimed, err)
	}
	r, err = repo.Find(context.Background(), 1, receipt.TaskNo)
	if err != nil || r.Run.Status != model.AgentRunStatusFailed || r.Run.ErrorCode != "provider_outcome_unknown" || writes.Load() != 2 {
		t.Fatalf("second recovery state: %+v %v", r, err)
	}
	var visible, replay string
	if err := db.QueryRow("SELECT content_text FROM agent_messages WHERE run_id=? AND role='assistant'", r.Run.ID).Scan(&visible); err != nil || visible != partial {
		t.Fatalf("older cipher overwrote committed text: %q %v", visible, err)
	}
	if err := db.QueryRow(`SELECT COALESCE(GROUP_CONCAT(JSON_UNQUOTE(JSON_EXTRACT(payload_json,'$.delta')) ORDER BY event_seq SEPARATOR ''),'') FROM agent_run_events WHERE run_id=? AND event_type='message.delta'`, r.Run.ID).Scan(&replay); err != nil || replay != partial {
		t.Fatalf("snapshot/replay disagreement: %q %v", replay, err)
	}
}

func TestAgentRunProcessorMySQLUsageRecoveryIsIdempotent(t *testing.T) {
	db, repo, cipher, worker, receipt := runMySQLFixture(t, nil)
	runMySQLPersistRecovery(t, db, repo, cipher, func(state *RunExecutionContext, record model.AgentRunRecord) {
		state.Phase, state.RequestSeq, state.VisibleText = RunPhaseUsagePending, 1, "方案完成"
		prices := state.Selection.Catalog
		usage := model.AgentModelUsage{RunID: record.Run.ID, UserID: 1, RequestSeq: 1, ProviderCode: record.Run.ProviderCode, ModelID: record.Run.ModelID, ResponseID: "resp_fixture", InputTokens: 100, CachedInputTokens: 5, OutputTokens: 20, InputPricePerMillion: prices.InputPricePerMillion, CachedInputPricePerMillion: prices.CachedInputPricePerMillion, OutputPricePerMillion: prices.OutputPricePerMillion, EstimatedCostMicroUSD: 176, Currency: "USD", RequestStatus: "success"}
		state.Pending = &RunResponseCheckpoint{ResponseID: "resp_fixture", Text: "方案完成", Status: "completed", Usage: runMySQLResult("").Usage, UsageRecord: usage}
		// Crash after usage committed but before moving the phase forward.
		if err := model.NewAgentUsageModel(db).Record(context.Background(), &usage); err != nil {
			t.Fatal(err)
		}
	})
	worker.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
		t.Fatal("persisted response recovery issued a new provider request")
		return nil, nil
	}
	if claimed, err := worker.RunOnce(context.Background()); err != nil || !claimed {
		t.Fatalf("usage recovery: %v %v", claimed, err)
	}
	r, err := repo.Find(context.Background(), 1, receipt.TaskNo)
	if err != nil || r.Run.Status != model.AgentRunStatusCompleted || r.Run.EstimatedCostMicroUSD != 176 || r.Run.InputTokens != 100 {
		t.Fatalf("recovered usage duplicated or lost: %+v %v", r, err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM agent_model_usage WHERE run_id=?", r.Run.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("usage duplicated: %d %v", count, err)
	}
}

func TestAgentRunProcessorMySQLPreparationRecoveryAndTerminalText(t *testing.T) {
	db, repo, _, worker, receipt := runMySQLFixture(t, nil)
	ctx := context.Background()
	claim, err := repo.Claim(ctx, time.Minute)
	if err != nil || claim == nil {
		t.Fatal(err)
	}
	if _, err = repo.Checkpoint(ctx, claim.Run.ID, claim.Run.LeaseOwner, model.AgentRunCheckpoint{Status: model.AgentRunStatusValidating, Stage: "read_files", Step: runStandardStep("read_files", "running")}); err != nil {
		t.Fatal(err)
	}
	// File I/O has not completed; the encrypted phase is still Ready. A restart
	// must resume preparing_files without trying to move the DB state backward.
	if _, err = repo.Checkpoint(ctx, claim.Run.ID, claim.Run.LeaseOwner, model.AgentRunCheckpoint{Status: model.AgentRunStatusPreparingFiles, Stage: "read_files", Release: true, RetryAfter: time.Second}); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE agent_runs SET next_retry_at=NULL WHERE id=?", claim.Run.ID); err != nil {
		t.Fatal(err)
	}
	worker.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
		return runMySQLResponder(func(context.Context, ResponsesRequest, func(string) error) (*ResponsesResult, error) {
			// Some valid streams deliver final/refusal text only at completion.
			return runMySQLResult("方案完成"), nil
		}), nil
	}
	if claimed, err := worker.RunOnce(ctx); err != nil || !claimed {
		t.Fatalf("file preparation recovery: %v %v", claimed, err)
	}
	r, err := repo.Find(ctx, 1, receipt.TaskNo)
	if err != nil || r.Run.Status != model.AgentRunStatusCompleted {
		t.Fatalf("preparation recovery result: %+v %v", r, err)
	}
	var replay string
	if err := db.QueryRow(`SELECT COALESCE(GROUP_CONCAT(JSON_UNQUOTE(JSON_EXTRACT(payload_json,'$.delta')) ORDER BY event_seq SEPARATOR ''),'') FROM agent_run_events WHERE run_id=? AND event_type='message.delta'`, r.Run.ID).Scan(&replay); err != nil || replay != "方案完成" {
		t.Fatalf("terminal-only text missing from persisted event replay: %q %v", replay, err)
	}
}

func TestAgentRunProcessorMySQLRejected429RetriesLegally(t *testing.T) {
	db, repo, _, worker, receipt := runMySQLFixture(t, nil)
	var calls atomic.Int32
	worker.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
		return runMySQLResponder(func(_ context.Context, _ ResponsesRequest, delta func(string) error) (*ResponsesResult, error) {
			if calls.Add(1) == 1 {
				return nil, &ResponsesError{Code: "rate_limited", HTTPStatus: 429, RequestStarted: true, Retryable: true}
			}
			if err := delta("方案完成"); err != nil {
				return nil, err
			}
			return runMySQLResult("方案完成"), nil
		}), nil
	}
	if claimed, err := worker.RunOnce(context.Background()); err != nil || !claimed {
		t.Fatalf("known rejection must checkpoint a legal retry: %v %v", claimed, err)
	}
	r, err := repo.Find(context.Background(), 1, receipt.TaskNo)
	if err != nil || r.Run.Status != model.AgentRunStatusRetryWaiting || r.Run.NextRetryAt == nil || calls.Load() != 1 {
		t.Fatalf("retry not scheduled: %+v %v", r, err)
	}
	if _, err := db.Exec("UPDATE agent_runs SET next_retry_at=NULL WHERE id=?", r.Run.ID); err != nil {
		t.Fatal(err)
	}
	if claimed, err := worker.RunOnce(context.Background()); err != nil || !claimed {
		t.Fatalf("retry recovery: %v %v", claimed, err)
	}
	r, err = repo.Find(context.Background(), 1, receipt.TaskNo)
	if err != nil || r.Run.Status != model.AgentRunStatusCompleted || calls.Load() != 2 || r.Run.InputTokens != 100 || r.Run.EstimatedCostMicroUSD != 176 {
		t.Fatalf("retry result: %+v calls=%d %v", r, calls.Load(), err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM agent_model_usage WHERE run_id=?", r.Run.ID).Scan(&count); err != nil || count != 2 {
		t.Fatalf("request sequence accounting: %d %v", count, err)
	}
}

func TestAgentRunProcessorMySQLChildRecoveryAndCancellation(t *testing.T) {
	for _, cancelRun := range []bool{false, true} {
		t.Run(map[bool]string{false: "completion", true: "cancel_started_child"}[cancelRun], func(t *testing.T) {
			var toolCalls, providerCalls atomic.Int32
			var executionID string
			runtime := &runMySQLTool{}
			db, repo, _, worker, receipt := runMySQLFixture(t, runtime)
			runtime.advance = func(_ context.Context, call ToolInvocation) (ToolOutcome, error) {
				n := toolCalls.Add(1)
				if n == 1 {
					executionID = call.ExecutionID
					return ToolOutcome{Status: "pending", ChildTaskNo: "fixture-child"}, nil
				}
				if call.ExecutionID != executionID || call.ChildTaskNo != "fixture-child" || call.CancelRequested != cancelRun {
					t.Error("child identity or cancellation flag lost on recovery")
				}
				if cancelRun {
					return ToolOutcome{Status: "cancelled", ChildTaskNo: "fixture-child", Output: json.RawMessage(`{"status":"cancelled"}`)}, nil
				}
				return ToolOutcome{Status: "completed", ChildTaskNo: "fixture-child", Output: json.RawMessage(`{"status":"completed","artifact_ids":["art_fixture"]}`)}, nil
			}
			worker.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
				return runMySQLResponder(func(_ context.Context, request ResponsesRequest, delta func(string) error) (*ResponsesResult, error) {
					if providerCalls.Add(1) == 1 {
						r := runMySQLResult("")
						r.OutputItems = []json.RawMessage{json.RawMessage(`{"id":"fc_fixture","type":"function_call","call_id":"call_fixture","name":"generate_image","arguments":"{\"prompt\":\"villa\"}","status":"completed"}`)}
						r.ToolCalls = []ToolCall{{CallID: "call_fixture", Name: "generate_image", OutputItemID: "fc_fixture", Arguments: json.RawMessage(`{"prompt":"villa"}`)}}
						return r, nil
					}
					if len(request.InputItems) < 3 {
						t.Error("function call/output replay lost")
					}
					if err := delta("方案完成"); err != nil {
						return nil, err
					}
					return runMySQLResult("方案完成"), nil
				}), nil
			}
			if claimed, err := worker.RunOnce(context.Background()); err != nil || !claimed {
				t.Fatalf("create child: %v %v", claimed, err)
			}
			r, err := repo.Find(context.Background(), 1, receipt.TaskNo)
			if err != nil || r.Run.Status != model.AgentRunStatusWaitingChildTask || r.Run.LeaseOwner != "" || toolCalls.Load() != 1 || providerCalls.Load() != 1 {
				t.Fatalf("pending child: %+v %v", r, err)
			}
			if cancelRun {
				if _, err := repo.Cancel(context.Background(), 1, receipt.TaskNo); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = db.Exec("UPDATE agent_runs SET next_retry_at=NULL WHERE id=?", r.Run.ID); err != nil {
				t.Fatal(err)
			}
			if claimed, err := worker.RunOnce(context.Background()); err != nil || !claimed {
				t.Fatalf("resolve child: %v %v", claimed, err)
			}
			r, err = repo.Find(context.Background(), 1, receipt.TaskNo)
			wantStatus, wantCalls := model.AgentRunStatusCompleted, int32(2)
			if cancelRun {
				wantStatus, wantCalls = model.AgentRunStatusCancelled, 1
			}
			if err != nil || r.Run.Status != wantStatus || providerCalls.Load() != wantCalls || toolCalls.Load() != 2 || r.Run.ContextCiphertext != "" {
				t.Fatalf("child terminal: %+v model calls=%d tool calls=%d err=%v", r, providerCalls.Load(), toolCalls.Load(), err)
			}
			var count int
			if err = db.QueryRow("SELECT COUNT(*) FROM agent_run_events WHERE run_id=? AND event_type='tool.started'", r.Run.ID).Scan(&count); err != nil || count != 1 {
				t.Fatalf("tool.started replayed after recovery: %d %v", count, err)
			}
		})
	}
}

// A tool's own model calls must pass the real state machine and land in the
// same usage journal as the main loop's requests.
func TestAgentRunProcessorMySQLMetersToolModelCalls(t *testing.T) {
	plan := newLLMJSONTestLeaf(1)
	db, repo, _, worker, receipt := runMySQLFixture(t, llmJSONTestRegistry(t, plan))
	var main, internal atomic.Int32
	worker.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
		return runMySQLResponder(func(_ context.Context, request ResponsesRequest, _ func(string) error) (*ResponsesResult, error) {
			if len(request.OutputSchema) > 0 {
				internal.Add(1)
				return runMySQLResult(`{"rooms":["主卧"]}`), nil
			}
			if main.Add(1) == 1 {
				return processorTestCallResult(1, "analyze_plan", `{"page":1}`), nil
			}
			return runMySQLResult("已识别"), nil
		}), nil
	}
	if claimed, err := worker.RunOnce(context.Background()); err != nil || !claimed {
		t.Fatalf("claimed=%v err=%v", claimed, err)
	}
	r, err := repo.Find(context.Background(), 1, receipt.TaskNo)
	if err != nil || r.Run.Status != model.AgentRunStatusCompleted || plan.calls != 1 || len(plan.errs) != 1 || plan.errs[0] != nil {
		t.Fatalf("run with a metered tool call: status=%s code=%s calls=%d errs=%v err=%v", r.Run.Status, r.Run.ErrorCode, plan.calls, plan.errs, err)
	}
	// Two main-loop requests and the tool's one, each 100 input and 20 output tokens at 176 micro-USD.
	var rows int
	if err := db.QueryRow("SELECT COUNT(*) FROM agent_model_usage WHERE run_id=?", r.Run.ID).Scan(&rows); err != nil || rows != 3 ||
		main.Load() != 2 || internal.Load() != 1 || r.Run.InputTokens != 300 || r.Run.OutputTokens != 60 || r.Run.EstimatedCostMicroUSD != 528 {
		t.Fatalf("usage not journaled once per request: rows=%d main=%d internal=%d tokens=%d/%d cost=%d err=%v", rows, main.Load(), internal.Load(), r.Run.InputTokens, r.Run.OutputTokens, r.Run.EstimatedCostMicroUSD, err)
	}
}

// Task progress a tool saves in one run is read back at the start of the next
// run of the same conversation, through the real state, lease and ownership checks.
func TestAgentRunProcessorMySQLTaskProgressCrossesRuns(t *testing.T) {
	plan := newTaskStateTool()
	registry := llmJSONTestRegistry(t, plan)
	db, repo, cipher, worker, first := runMySQLFixture(t, registry)
	ctx := context.Background()
	if err := model.NewAITaskModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	applyAgentMigrationFile(t, ctx, db, "agent_tools_v1_up.sql")
	tasks := model.NewAgentTaskModel(db)
	worker.Tasks = tasks
	// Round two explicitly requests analysis of its own PDF. Its frozen
	// intent must authorize the analysis tool which writes this fixture's progress.
	if err := model.NewOSSFileModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	files := NewAttachmentService(model.NewAgentAttachmentModel(db), &acceptanceObjects{objects: make(map[string][]byte)})
	pdf, err := files.Upload(ctx, 1, first.ConversationID, "二层.pdf", acceptancePDF())
	if err != nil {
		t.Fatal(err)
	}
	worker.files = files
	var inputs []string
	execSeen := 0
	worker.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
		return runMySQLResponder(func(_ context.Context, req ResponsesRequest, _ func(string) error) (*ResponsesResult, error) {
			raw, _ := json.Marshal(req.InputItems)
			inputs = append(inputs, string(raw))
			// The second run is created through Create, so it starts with the
			// planning phase; the planner must return a resolvable goal JSON.
			if req.IntentFormat {
				return runMySQLIntentResult(t, acceptanceIntentReply(t, "analyze", []string{pdf.AttachmentID}, "", 0).text), nil
			}
			// The frozen-goal marker only exists in the approved execution of
			// the second run: call the tool once there, then wrap up.
			if strings.Contains(string(raw), "本次经应用校验的任务目标") {
				execSeen++
				if execSeen == 1 {
					return processorTestCallResult(1, "analyze_plan", `{"page":1}`), nil
				}
			}
			// Once the tool has answered, the model wraps up.
			if strings.Contains(string(raw), `\"version\":`) {
				return runMySQLResult("已保存设计说明"), nil
			}
			return processorTestCallResult(1, "analyze_plan", `{"page":1}`), nil
		}), nil
	}
	if claimed, err := worker.RunOnce(ctx); err != nil || !claimed {
		t.Fatalf("first run: claimed=%v err=%v", claimed, err)
	}
	record, err := repo.Find(ctx, 1, first.TaskNo)
	if err != nil || record.Run.Status != model.AgentRunStatusCompleted || plan.missing {
		t.Fatalf("first run did not save task progress: status=%s err=%v missing=%v", record.Run.Status, err, plan.missing)
	}
	saved, err := tasks.Load(ctx, 1, record.Run.ConversationID)
	if err != nil || saved == nil || saved.Version != 1 || string(saved.Document) != `{"sections":["设计说明"]}` {
		t.Fatalf("task state after the first run: %+v err=%v", saved, err)
	}
	catalog, _ := agentCatalogTestService()
	second, err := NewRunService(repo, catalog, cipher, registry).Create(ctx, 1, CreateRunInput{ClientRequestID: "mysql_progress_second", ModelCode: "design_pro", Prompt: "继续分析附上的二层图纸", AttachmentIDs: []string{pdf.AttachmentID}, ConversationID: first.ConversationID})
	if err != nil || second.Status != model.AgentRunStatusQueued {
		t.Fatalf("second run in the conversation: status=%s err=%v", second.Status, err)
	}
	if claimed, err := worker.RunOnce(ctx); err != nil || !claimed {
		t.Fatalf("second run: claimed=%v err=%v", claimed, err)
	}
	if record, err = repo.Find(ctx, 1, second.TaskNo); err != nil || record.Run.Status != model.AgentRunStatusCompleted {
		t.Fatalf("second run: status=%s err=%v code=%s message=%s", record.Run.Status, err, record.Run.ErrorCode, record.Run.ErrorMessage)
	}
	// Round one starts blind; round two opens with what round one saved.
	if strings.Contains(inputs[0], "任务进展") || !strings.Contains(inputs[2], "任务进展") || !strings.Contains(inputs[2], `\"document\":{\"sections\":[\"设计说明\"]}`) {
		t.Fatalf("task progress did not cross runs: first=%s second=%s", inputs[0], inputs[2])
	}
	if saved, _ = tasks.Load(ctx, 1, record.Run.ConversationID); saved.Version != 2 {
		t.Fatalf("second run did not extend the task state: %+v", saved)
	}
}
