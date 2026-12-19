package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"service/model"
)

func TestPlanStepLegacySnapshotClosesStaleProgress(t *testing.T) {
	for _, status := range []string{"failed", "cancelled", "executing_tool"} {
		t.Run(status, func(t *testing.T) {
			service, repo, _, _ := queryFixture()
			snap := repo.snapshot
			start := time.Unix(110, 0)
			snap.Run.Status, snap.Run.CurrentStage, snap.Run.UsageUnknown = status, "analyze_plan_2", true
			snap.Messages[1].ContentText = "我先核对楼层和房间，再列出出图清单和费用。\n"
			snap.Steps = []model.AgentQueryStep{
				{StepCode: "analyze_plan_2", ToolName: "analyze_plan", StepOrder: 101, Status: "running", StartedAt: &start},
				{StepCode: "finalize_result", StepOrder: 900, Status: "running", StartedAt: &start},
			}
			if status == "failed" {
				snap.Run.ErrorCode = "provider_error"
				snap.Steps[0].Status, snap.Steps[0].ErrorCode = "failed", "provider_error"
			}
			view, err := service.RunSnapshot(context.Background(), 41, snap.Run.TaskNo)
			if err != nil {
				t.Fatal(err)
			}
			if status == "executing_tool" {
				if view.Steps[0].Status != "running" || view.Steps[1].Status != "pending" || view.Steps[1].StartedAt != nil || view.AssistantMessage.ContentText == "" {
					t.Errorf("overlapping live steps: %+v", view.Steps)
				}
				return
			}
			if view.Steps[1].Status != "skipped" || view.Steps[1].StartedAt != nil || view.Steps[0].Status == "running" || view.AssistantMessage.ContentText != "" {
				t.Errorf("stale terminal state: %+v text=%q", view.Steps, view.AssistantMessage.ContentText)
			}
			if status == "failed" && (!strings.Contains(view.ErrorMessage, "平面图识别") || view.ErrorMessage != view.Steps[0].ErrorMessage || !view.Usage.Unknown || view.Retryable) {
				t.Errorf("unhelpful failure: %s, retry=%t", view.ErrorMessage, view.Retryable)
			}
			if snap.Steps[1].Status != "running" || snap.Messages[1].ContentText == "" {
				t.Error("projection changed the durable history")
			}
			repo.detail.Runs[0] = snap.Run
			detail, err := service.Conversation(context.Background(), 41, snap.Run.ConversationNo, "", 3)
			if err != nil || len(detail.Messages) != 2 || detail.Messages[1].ContentText != "" {
				t.Errorf("stale history message: %v %+v", err, detail.Messages)
			}
			snap.Messages[1].ContentText += "已识别一层，二层待核对。"
			updated, err := service.RunSnapshot(context.Background(), 41, snap.Run.TaskNo)
			if err != nil || !strings.Contains(updated.AssistantMessage.ContentText, "已识别一层") {
				t.Errorf("lost real partial result: %v", err)
			}
		})
	}
}

func TestPlanStepMySQLRecognitionRejectedAfterReadDocument(t *testing.T) {
	var reached []string
	registry := llmJSONTestRegistry(t, newLLMJSONTestLeaf(1))
	read := feedbackLeaf(registryTestDefinition("read_document", registryTestPlanSchema), []ToolOutcome{{Status: "completed", Output: json.RawMessage(`{"pages":1}`)}}, &reached)
	if err := registry.Register(read, ToolSpec{Label: "拆分文档"}); err != nil {
		t.Fatal(err)
	}
	registry.Enable("read_document", "analyze_plan", "generate_image")
	db, repo, _, worker, receipt := runMySQLFixture(t, registry)
	ctx := context.Background()
	calls := 0
	worker.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
		return runMySQLResponder(func(_ context.Context, req ResponsesRequest, _ func(string) error) (*ResponsesResult, error) {
			calls++
			r, err := repo.Find(ctx, 1, receipt.TaskNo)
			if err != nil {
				t.Fatal(err)
			}
			var active string
			if err = db.QueryRow("SELECT COALESCE(GROUP_CONCAT(step_code ORDER BY step_order),'') FROM agent_run_steps WHERE run_id=? AND status='running'", r.Run.ID).Scan(&active); err != nil {
				t.Fatal(err)
			}
			switch calls {
			case 1:
				return processorTestCallResult(1, "read_document", `{"page":1}`), nil
			case 2:
				if active != "" || r.Run.CurrentStage != "plan_next_step" || r.Run.Status != "waiting_tool" {
					t.Errorf("premature finalization: active=%s stage=%s status=%s", active, r.Run.CurrentStage, r.Run.Status)
				}
				return alwaysCallPlan(2), nil
			case 3:
				if active != "analyze_plan_2" || req.SchemaName != "floor_plan" {
					t.Errorf("overlap during recognition: active=%s schema=%s", active, req.SchemaName)
				}
				return nil, &ResponsesError{Code: "provider_error", HTTPStatus: 400, RequestStarted: true}
			default:
				t.Fatal("provider rejection was retried")
				return nil, nil
			}
		}), nil
	}
	if claimed, err := worker.RunOnce(ctx); !claimed || err != nil {
		t.Fatalf("run: %v %v", claimed, err)
	}
	r, err := repo.Find(ctx, 1, receipt.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 3 || r.Run.Status != "failed" || r.Run.ErrorCode != "plan_request_rejected" || !strings.Contains(r.Run.ErrorMessage, "平面图识别") {
		t.Errorf("calls=%d status=%s code=%s message=%s", calls, r.Run.Status, r.Run.ErrorCode, r.Run.ErrorMessage)
	}
	var states string
	if err = db.QueryRow("SELECT GROUP_CONCAT(status ORDER BY step_order) FROM agent_run_steps WHERE run_id=?", r.Run.ID).Scan(&states); err != nil || states != "completed,completed,completed,failed,skipped" {
		t.Errorf("terminal steps=%s err=%v", states, err)
	}
	var skippedEvents, startedEvents int
	if err = db.QueryRow(`SELECT COALESCE(SUM(payload_json->>'$.status'='skipped'),0), COALESCE(SUM(payload_json->>'$.status'='running'),0) FROM agent_run_events WHERE run_id=? AND event_type='step.updated' AND payload_json->>'$.step'='finalize_result'`, r.Run.ID).Scan(&skippedEvents, &startedEvents); err != nil || skippedEvents != 1 || startedEvents != 0 {
		t.Errorf("final steps in event replay: skipped=%d started=%d err=%v", skippedEvents, startedEvents, err)
	}
	query := NewQueryService(model.NewAgentQueryModel(db), nil, nil, registry)
	view, err := query.RunSnapshot(ctx, 1, receipt.TaskNo)
	if err != nil || view.ErrorCode != "plan_request_rejected" || view.Retryable || !view.Usage.Unknown || view.ErrorMessage != r.Run.ErrorMessage {
		t.Errorf("reloaded rejection: code=%s usage=%+v error=%v", view.ErrorCode, view.Usage, err)
	}
}
