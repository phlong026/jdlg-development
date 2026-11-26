package component

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"service/config"
	"service/model"
)

// This fixture records boundaries; transactional billing/idempotency is covered
// separately against real MySQL in the model package.
type agentDrawRepositoryFixture struct {
	task             *model.AIDrawTask
	pricing          model.AIPricing
	created          model.AIDrawCreateInput
	frozen           model.AIDrawFrozen
	replay           bool
	settlements      []model.AIDrawSettlement
	settleFailures   int
	dispatchErr      error
	dispatches       int
	recovery         []int
	recoveryCalls    int
	recoveryFailOnce bool
}

func (s *agentDrawRepositoryFixture) Create(_ context.Context, in model.AIDrawCreateInput, freeze func(model.AIPricing) (model.AIDrawFrozen, error)) (*model.AIDrawTask, error) {
	s.created = in
	if s.replay {
		return s.task, nil
	}
	frozen, err := freeze(s.pricing)
	if err != nil {
		return nil, err
	}
	s.frozen = frozen
	s.task = &model.AIDrawTask{AITask: model.AITask{TaskNo: in.TaskNo, Scene: in.Scene, UserID: in.UserID, RequestPayload: frozen.PayloadJSON}, RequestedCount: frozen.GenerateCount}
	return s.task, nil
}
func (s *agentDrawRepositoryFixture) GetByTaskNo(context.Context, string) (*model.AIDrawTask, error) {
	return s.task, nil
}
func (s *agentDrawRepositoryFixture) GetOwned(_ context.Context, userID int64, no string) (*model.AIDrawTask, error) {
	if s.task == nil || s.task.UserID != userID || s.task.TaskNo != no {
		return nil, model.ErrAIDrawNotFound
	}
	return s.task, nil
}
func (s *agentDrawRepositoryFixture) BeginDispatch(context.Context, string) (*model.AIDrawTask, error) {
	s.dispatches++
	return s.task, s.dispatchErr
}
func (s *agentDrawRepositoryFixture) Settle(_ context.Context, input model.AIDrawSettlement) (*model.AIDrawTask, error) {
	s.settlements = append(s.settlements, input)
	if s.settleFailures > 0 {
		s.settleFailures--
		return nil, model.ErrAIDrawUnavailable
	}
	return s.task, nil
}
func (s *agentDrawRepositoryFixture) CancelPending(context.Context, int64, string, *model.AIDrawAgentGuard) (*model.AIDrawTask, error) {
	return s.task, nil
}
func (s *agentDrawRepositoryFixture) ReleaseUnsent(context.Context, string) error { return nil }
func (s *agentDrawRepositoryFixture) RequeueUnsent(ctx context.Context, limit int) (int, error) {
	s.recoveryCalls++
	if limit != 100 {
		return 0, model.ErrAIDrawInvalid
	}
	if s.recoveryFailOnce {
		s.recoveryFailOnce = false
		return 0, model.ErrAIDrawUnavailable
	}
	if len(s.recovery) == 0 {
		return 0, nil
	}
	n := s.recovery[0]
	s.recovery = s.recovery[1:]
	return n, ctx.Err()
}

func TestAgentDrawServiceFreezesControlledPayload(t *testing.T) {
	repo := &agentDrawRepositoryFixture{pricing: model.AIPricing{Stones: 7, ExtraConfig: sql.NullString{Valid: true, String: `{"generate_count":2}`}}}
	service := NewAIDrawService(repo)
	payload := map[string]interface{}{"prompt": "modern home", "style": "写实", "agent_billing": map[string]interface{}{"unit_stones": 0}, "agent_source_artifact_id": "foreign"}
	result, err := service.Create(context.Background(), AIDrawCreateInput{UserID: 41, Scene: "ai_draw_single", Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.TaskNo) != 32 || result.RequestedCount != 2 || repo.created.UserID != 41 {
		t.Fatalf("freeze result: %+v", result)
	}
	var frozen map[string]interface{}
	if json.Unmarshal([]byte(result.RequestPayload), &frozen) != nil {
		t.Fatal("invalid frozen payload")
	}
	if frozen["agent_billing"] != nil || frozen["agent_source_artifact_id"] != nil || frozen["generate_count"] != float64(2) || !strings.Contains(frozen["prompt"].(string), "modern home") {
		t.Fatal("unsafe frozen payload")
	}
	if payload["generate_count"] != nil || payload["prompt"] != "modern home" || payload["agent_billing"] == nil {
		t.Fatal("caller payload was modified")
	}
	payload["prompt"] = "mutated later"
	if strings.Contains(result.RequestPayload, "mutated later") {
		t.Fatal("frozen payload changed after create")
	}
}

func TestAgentDrawServicePreparedPromptAndCountBounds(t *testing.T) {
	guard := &model.AIDrawAgentGuard{RunID: 71, ExecutionID: "tool_stable", AttachmentIDs: []string{"att_owned"}}
	prompt := "Keep the original structure, camera and footprint. Change the facade only."
	for _, tc := range []struct {
		name, scene string
		count       interface{}
		agent       bool
		wantCount   int64
		wantErr     bool
	}{
		{"prepared", "ai_draw_single", float64(1), true, 1, false}, {"fractional", "ai_draw_single", 1.5, true, 0, true}, {"too_many", "ai_draw_single", 4, true, 0, true}, {"zero", "ai_draw_single", 0, true, 0, true}, {"chat_one", "ai_chat_multi", 3, false, 1, false}, {"building_code_one", "building_code_chat", 3, false, 1, false}, {"legacy_clamps", "ai_draw_single", 5, false, 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &agentDrawRepositoryFixture{}
			in := AIDrawCreateInput{UserID: 41, Scene: tc.scene, PreparedPrompt: true, Payload: map[string]interface{}{"prompt": prompt, "generate_count": tc.count}}
			if tc.agent {
				in.Agent = guard
			}
			got, err := NewAIDrawService(repo).Create(context.Background(), in)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Create error=%v wantErr=%v", err, tc.wantErr)
			}
			if err != nil {
				return
			}
			if got.RequestedCount != tc.wantCount {
				t.Fatalf("count=%d want=%d", got.RequestedCount, tc.wantCount)
			}
			if tc.agent {
				var frozen map[string]interface{}
				_ = json.Unmarshal([]byte(got.RequestPayload), &frozen)
				if frozen["prompt"] != prompt || repo.created.Agent != guard {
					t.Fatal("prepared structural prompt/guard changed")
				}
			}
		})
	}
}

func TestAgentDrawServiceReplayDoesNotRefreeze(t *testing.T) {
	repo := &agentDrawRepositoryFixture{replay: true, task: &model.AIDrawTask{AITask: model.AITask{TaskNo: "frozen", StonesUsed: 17}, Reused: true}, pricing: model.AIPricing{Stones: 999}}
	// The store returns an existing request before price/prompt resolution; the
	// new invalid count would fail only if its local freeze callback were run.
	got, err := NewAIDrawService(repo).Create(context.Background(), AIDrawCreateInput{UserID: 41, Scene: "ai_draw_single", Agent: &model.AIDrawAgentGuard{}, Payload: map[string]interface{}{"generate_count": 99}})
	if err != nil || got.StonesUsed != 17 || !got.Reused || repo.frozen.PayloadJSON != "" {
		t.Fatalf("replay refroze request: %+v err=%v", got, err)
	}
}

func TestAgentDrawCallbackUsesSharedSettlement(t *testing.T) {
	for _, scene := range []string{"ai_chat_single", "ai_chat_multi", "building_code_chat"} {
		t.Run(scene, func(t *testing.T) {
			task := &model.AIDrawTask{AITask: model.AITask{TaskNo: "legacy_chat", UserID: 41, Scene: scene, StonesUsed: 7}, RequestedCount: 1}
			repo := &agentDrawRepositoryFixture{task: task}
			processor := &AITaskProcessor{drawService: NewAIDrawService(repo)}
			// No wallet/task models are injected: this callback must use the shared
			// settlement transaction and preserve legacy JSON (non-image) chat output.
			processor.handleTaskResult(&task.AITask, &AITaskResult{Success: true, ResultURL: "https://public.example.test/chat.json", UsedModel: "test-chat", APIEndpoint: "https://provider.example.test/chat?key=secret"})
			if len(repo.settlements) != 1 {
				t.Fatal("not settled once")
			}
			settled := repo.settlements[0]
			if settled.Status != "success" || settled.GeneratedCount != 1 || strings.Contains(settled.APIEndpoint, "secret") || !strings.Contains(string(settled.ResultPayload), "chat.json") {
				t.Fatalf("chat settlement changed: %+v", settled)
			}
		})
	}
}

func TestAgentDrawCallbackPrivateManifestAndIdempotentRetry(t *testing.T) {
	_, task, _ := agentDrawFixture(t)
	repo := &agentDrawRepositoryFixture{task: task.agentTask, settleFailures: 1}
	processor := &AITaskProcessor{drawService: NewAIDrawService(repo)}
	manifest := &AgentImageManifest{Version: 1, Images: []AgentStoredImage{{Index: 0, Raw: AgentStoredObject{ObjectKey: "private-key"}}}}
	processor.handleTaskResult(&task.agentTask.AITask, &AITaskResult{AgentOutcome: "uncertain", AgentErrorCode: "result_watermark_failed", AgentManifest: manifest, Error: "raw secret error", ResultURL: "https://secret-provider.test/result", ResultURLs: []string{"secret-url"}, APIEndpoint: "https://provider.example.test/generate?api_key=secret", ResultData: map[string]interface{}{"secret": "response"}})
	if len(repo.settlements) != 2 {
		t.Fatal("immutable settlement was not retried")
	}
	first, last := repo.settlements[0], repo.settlements[1]
	if first.Status != "uncertain" || first.GeneratedCount != 0 || string(first.ResultPayload) != string(last.ResultPayload) || !strings.Contains(string(first.ResultPayload), "agent_storage") {
		t.Fatal("lost private recovery manifest")
	}
	if strings.Contains(string(first.ResultPayload), "secret") || strings.Contains(first.ErrorMessage, "secret") || strings.Contains(first.APIEndpoint, "secret") {
		t.Fatal("provider content escaped into settlement")
	}
	processor.handleTaskResult(&task.agentTask.AITask, &AITaskResult{AgentOutcome: "unchanged"})
	if len(repo.settlements) != 2 {
		t.Fatal("duplicate dispatcher settled the winning request")
	}
	processor.handleTaskResult(&task.agentTask.AITask, &AITaskResult{AgentOutcome: "failed", PreDispatchFailure: true, AgentErrorCode: "reference_unavailable"})
	if !repo.settlements[2].PreDispatchFailure {
		t.Fatal("pre-dispatch failure lost its conditional settlement fence")
	}
}

func TestAgentDrawRecoveryExhaustsStartupPagesAndRetriesFailure(t *testing.T) {
	repo := &agentDrawRepositoryFixture{recovery: []int{100, 100, 37}, recoveryFailOnce: true}
	processor := &AITaskProcessor{drawService: NewAIDrawService(repo), stopChan: make(chan struct{})}
	if processor.recoverUnsent() {
		t.Fatal("failed startup recovery reported complete")
	}
	if !processor.recoverUnsent() || repo.recoveryCalls != 4 || len(repo.recovery) != 0 {
		t.Fatal("startup recovery silently abandoned tasks beyond first page")
	}
}

func TestAgentDrawProcessorTrustsDatabaseAndDefersPrivateReads(t *testing.T) {
	_, task, _ := agentDrawFixture(t)
	task.agentTask.RequestPayload = `{"prompt":"frozen private prompt","agent_reference_attachment_ids":["att_one"],"generate_count":1}`
	repo := &agentDrawRepositoryFixture{task: task.agentTask}
	pool := &RequestPool{running: true, taskQueue: make(chan *aiTaskWrapper, 1)}
	processor := &AITaskProcessor{drawService: NewAIDrawService(repo), requestPool: pool, cfg: &config.Config{AI: config.AIConfig{LaoZhangAPIKey: "test-key"}}}
	resolved := 0
	processor.SetPrivateReferenceResolver(agentDrawResolverFunc(func(context.Context, string, int64) ([]PrivateReferenceImage, error) {
		resolved++
		return nil, errors.New("not at submit")
	}))
	if err := processor.submitTask(&task.agentTask.AITask); err != nil {
		t.Fatal(err)
	}
	queued := <-pool.taskQueue
	defer queued.taskCtx.Cancel()
	if resolved != 0 || repo.dispatches != 0 || queued.taskCtx.agentTask == nil || queued.taskCtx.privateResolver == nil || queued.taskCtx.Prompt != "frozen private prompt" || len(queued.taskCtx.FallbackConfigs) != 0 {
		t.Fatal("private task was materialized/rewritten/fallback-enabled before dequeue")
	}
	task.agentTask.DispatchState = "request_sent"
	if err := processor.submitTask(&task.agentTask.AITask); err != nil || len(pool.taskQueue) != 0 {
		t.Fatal("request_sent task was resent")
	}
	task.agentTask.DispatchState = "queued"
	task.agentTask.ExecutionID = "wrong-binding"
	if err := processor.submitTask(&task.agentTask.AITask); !errors.Is(err, model.ErrAIDrawInvalid) {
		t.Fatal("invalid DB binding was treated as legacy")
	}
}

func TestAgentDrawLegacyDequeueAlsoRequiresDispatchFence(t *testing.T) {
	pool := &RequestPool{}
	task := CreateAITaskContext("legacy", 41, "ai_chat", nil, nil, nil, "", "", nil)
	defer task.Cancel()
	called := 0
	task.agentDispatch = func(context.Context) error { called++; return model.ErrAIDrawDispatchAlreadyStarted }
	result := pool.executeAITask(task)
	if result.AgentOutcome != "unchanged" || called != 1 {
		t.Fatal("duplicate legacy queue item reached provider execution")
	}
}
