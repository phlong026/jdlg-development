package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"service/model"
)

func TestMobilePlanSnapshotOnlyOffersVerifiedRetryAndFreshQuote(t *testing.T) {
	service, record, g, _ := designQueryFixture(t)
	record.Run.Status = model.AgentRunStatusFailed
	record.Run.IsCurrent = true
	g.Quote = designQuote{Code: "123456789a", Unit: 9, IssuedRun: 60}
	g.Items[2].ExecutionID = ""
	p := queryDesignRun(t, service, record, g).DesignProgress
	if p == nil || p.Items[2].Status != "failed" || len(p.BatchToken) != 32 || p.UnitStones != 9 {
		t.Fatalf("expected one retry: %+v", p)
	}
	prior := p.BatchToken
	record.Run.IsCurrent = false
	if q := queryDesignRun(t, service, record, g).DesignProgress; q.BatchToken != "" {
		t.Fatal("history permits payment")
	}
	record.Run.IsCurrent = true
	g.Items[2].ExecutionID = "not-yet-settled"
	p = queryDesignRun(t, service, record, g).DesignProgress
	if p.Items[2].Status != "unknown" || p.BatchToken != "" {
		t.Fatal("ambiguous result offered for retry", p)
	}
	g.Items[2].ExecutionID = ""
	g.Quote.Unit = 11
	if q := queryDesignRun(t, service, record, g).DesignProgress; q.BatchToken == prior || q.BatchToken == "" {
		t.Fatal("price change did not replace confirmation")
	}
	record.Run.Status = model.AgentRunStatusWaitingChildTask
	if q := queryDesignRun(t, service, record, g).DesignProgress; q.BatchToken != "" {
		t.Fatal("running task permits second batch")
	}
}

func TestMobileBatchScopeAndOrderAreServerEnforced(t *testing.T) {
	_, _, g, _ := designQueryFixture(t)
	g.Quote = designQuote{Code: "123456789a", Unit: 9, IssuedRun: 60}
	g.Items[2].ExecutionID = ""
	g.Items = append(g.Items, DesignTarget{ID: "D1P2", Kind: "color_plan"}, DesignTarget{ID: "D1P3", Kind: "color_plan", ExecutionID: "unknown"}, DesignTarget{ID: "D1P4", Kind: "color_plan"})
	g.Items[2].RoomBox = &analyzePlanBox{Width: 20, Height: 20}
	token := g.batchToken()
	for _, ids := range []string{"", "D1P1", "D1P1R1", "D1P3", "D1P99", "D1P2 D1P2", "D1P2 D1P4 D1P1R2 D1P3", "D1P4 后续自动出图"} {
		if g.acceptsBatch("按计划出图 "+token+" "+ids, 71) {
			t.Errorf("unsafe selection %q", ids)
		}
	}
	cmd := "按计划出图 " + token + " D1P4 D1P1R2"
	if !g.acceptsBatch(cmd, 71) || g.acceptsBatch(cmd, 72) || g.acceptsBatch("按计划出图 "+strings.Repeat("0", 32)+" D1P2", 71) {
		t.Fatal("freshness")
	}
	g.PageAssets = map[string]model.AgentInternalObject{"D1P1": imageToolInternalRef(7, 3, 1), "D1P4": imageToolInternalRef(7, 3, 4)}
	store := &taskStateFake{state: &model.AgentTaskState{}}
	if err := g.store(store.state); err != nil {
		t.Fatal(err)
	}
	x := &runProcessorExecution{p: &RunProcessor{Tasks: store}, lease: &runProcessorLease{}, state: &RunExecutionContext{DesignPolicy: true, DesignVersion: g.Version, PreviousRunID: 71, Prompt: cmd}}
	x.lease.claim.Run.ID = 72
	ctx := context.Background()
	var prepared designGoal
	next, _, err := prepared.prepareMobileBatch(cmd, 71, 72, store.state.Goal)
	if err != nil {
		t.Fatal(err)
	}
	store.state.Goal = next
	current, _ := loadDesignGoal(store.state)
	if !slices.Equal(current.BatchTargets, []string{"D1P4", "D1P1R2"}) || len(current.Items) != 6 || current.acceptsBatch(cmd, 72) {
		t.Fatalf("wrong targets %+v", current.BatchTargets)
	}
	claim := func(id, kind, exec string) (ToolInvocation, error) {
		in := ToolInvocation{Tasks: store, TaskClaim: x.taskClaim(), Claim: x.lease.claim, ExecutionID: exec, Call: ToolCall{Name: "generate_image", Arguments: json.RawMessage(`{"step_name":"` + id + `","purpose":"` + kind + `","generate_count":1}`)}}
		var err error
		in.DesignTarget, err = x.claimDesignTarget(ctx, &in)
		return in, err
	}
	if _, err := claim("D1P1R2", "room_render", "wrong"); !errors.Is(err, errDesignNotAllowed) {
		t.Fatal("ignored ordering", err)
	}
	if _, err := claim("D1P2", "color_plan", "outside"); !errors.Is(err, errDesignNotAllowed) {
		t.Fatal("drew unselected page", err)
	}
	first, err := claim("D1P4", "color_plan", "first")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := claim("D1P4", "color_plan", "first"); err != nil {
		t.Fatal("child reconciliation blocked", err)
	}
	if err := x.settleDesign(ctx, first, ToolOutcome{Status: "failed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := claim("D1P4", "color_plan", "duplicate"); !errors.Is(err, errDesignNotAllowed) {
		t.Fatal("retried within a paid batch", err)
	}
	second, err := claim("D1P1R2", "room_render", "second")
	if err != nil {
		t.Fatal(err)
	}
	current, _ = loadDesignGoal(store.state)
	if current.allowsDrawing(72) || !current.incompleteBatch(72) || current.Items[0].ArtifactID == "" {
		t.Fatal("lost prior result or exceeded approved batch")
	}
	if err := x.settleDesign(ctx, second, ToolOutcome{Status: "cancelled"}); err != nil {
		t.Fatal(err)
	}
	current, _ = loadDesignGoal(store.state)
	if current.Items[2].RunID != 0 || current.allowsDrawing(72) {
		t.Fatal("cancelled item marked failed or resubmitted")
	}
}

func TestMobileBatchNeverExpandsAfterSample(t *testing.T) {
	g := designGoal{Version: 3, LastRun: 7, Intent: model.AgentIntentPlan{Workflow: "room_render"}, Items: []DesignTarget{{ID: "D1P1R1", Label: "待核实房间", ExecutionID: "child"}, {ID: "D1P2R1", Label: "未选客厅"}, {ID: "D1P2R2", Label: "只做卧室"}}}
	g.refreshQuote(8, "style", 7)
	if g.allowsDrawing(7) {
		t.Fatal("multi-item plan bypassed first approval")
	}
	if strings.Contains(g.statusText(), "本轮先做：待核实房间") {
		t.Fatal("unknown delivery quoted as payable")
	}
	if err := g.approveBatch("按计划出图 "+g.batchToken()+" D1P2R2", 7, 8); err != nil {
		t.Fatal(err)
	}
	g.Items[2].ArtifactID = "art_done"
	if g.authorize("继续", 9, nil) || g.allowsDrawing(9) || strings.Contains(g.statusText(), "回复「继续」") {
		t.Fatal("sample continued into unselected work")
	}
}

func TestMobileBatchAdmissionDoesNotLosePlanOnModelChange(t *testing.T) {
	_, _, g, _ := designQueryFixture(t)
	g.Quote = designQuote{Code: "123456789a", Unit: 9, IssuedRun: 60}
	g.Items[2].ExecutionID = ""
	in := runServiceInputFixture()
	in.Prompt = "按计划出图 " + g.batchToken() + " D1P1R2"
	in.ConversationID = "conv_" + strings.Repeat("1", 32)
	for _, textOnly := range []bool{true, false} {
		s, repo, _, data, _ := newRunServiceFixture(t)
		if textOnly {
			data.entries[0].CapabilityJSON = `["text"]`
		}
		s.tools = &runServiceToolFixture{}
		repo.seed = func(seed *model.AgentRunSeed) {
			raw, _ := json.Marshal(g)
			if _, _, err := repo.spec.PrepareDesignBatch(71, 73, raw); err != nil {
				t.Fatal("valid selection rejected")
			}
			seed.PreviousRunID = 71
		}
		if _, err := s.Create(context.Background(), 41, in); !errors.Is(err, ErrModelCapability) || repo.record != nil {
			t.Fatalf("model capability gate text=%v: err %v, committed=%v", textOnly, err, repo.record != nil)
		}
	}
}

func TestMobileMySQLCancelBeforeClaimKeepsEditablePlan(t *testing.T) {
	ctx := context.Background()
	registry := NewToolRegistry()
	designTestRegister(t, registry, NewReadDocumentTool(nil), ReadDocumentToolSpec())
	designTestRegister(t, registry, NewAnalyzePlanTool(), AnalyzePlanToolSpec())
	designTestRegister(t, registry, NewImageToolRuntime(&imageToolDrawFake{}, designTestArtifacts{}), ImageToolSpec())
	registry.Enable("read_document", "analyze_plan", "generate_image")
	db, repo, cipher, _, initial := runMySQLV2Fixture(t, registry)
	applyAgentMigrationFile(t, ctx, db, "agent_tools_v1_up.sql")
	prior, err := repo.Find(ctx, 1, initial.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	id := prior.Run.ID
	g := designGoal{Version: id, LastRun: id, Intent: model.AgentIntentPlan{Domain: "architecture", Action: "generate", Workflow: "room_render", Scope: "all", ExpectedOutput: "image", Target: "按房间出图"}}
	page := designFixturePage(1, "一层", 4)
	page.Source = "att_" + strings.Repeat("1", 32)
	g.Sources = []string{page.Source}
	g.PageAssets = map[string]model.AgentInternalObject{"D1P1": page.Reference}
	g.Items, _ = g.selectTargets([]designPage{page})
	g.refreshQuote(5, "style", id)
	goal, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO agent_tasks(user_id,conversation_id,goal_json) VALUES(1,?,?)", prior.Run.ConversationID, goal); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE agent_runs SET status='completed' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	catalog, _ := agentCatalogTestService()
	svc := NewRunService(repo, catalog, cipher, registry)
	in := runServiceInputFixture()
	in.ConversationID = initial.ConversationID
	in.Prompt = "按计划出图 " + g.batchToken() + " D1P1R3"
	noTools := NewRunService(repo, catalog, cipher, nil)
	if _, err := noTools.Create(ctx, 1, in); !errors.Is(err, ErrModelCapability) {
		t.Fatal("expected absent tool rollback", err)
	}
	accepted, err := svc.Create(ctx, 1, in)
	if err != nil {
		t.Fatal(err)
	}
	if repeat, err := svc.Create(ctx, 1, in); err != nil || !repeat.Reused || repeat.TaskNo != accepted.TaskNo {
		t.Fatal("same click not reused", err)
	}
	if _, err = svc.Cancel(ctx, 1, accepted.TaskNo); err != nil {
		t.Fatal(err)
	}
	snap, err := model.NewAgentQueryModel(db).OwnedRunSnapshot(ctx, 1, accepted.TaskNo)
	if err != nil || snap.Run.Status != "cancelled" || !snap.Run.IsCurrent || len(snap.DesignGoal) == 0 {
		t.Fatal("queued cancellation lost the plan", err)
	}
	var after designGoal
	if json.Unmarshal(snap.DesignGoal, &after) != nil || after.LastRun != snap.Run.ID || after.batchToken() == "" || after.batchToken() == g.batchToken() || after.Attempts != 0 {
		t.Fatal("cancellation must rotate the token without a drawing")
	}
	query, _, _, _ := queryFixture()
	query.repo = model.NewAgentQueryModel(db)
	view, err := query.RunSnapshot(ctx, 1, accepted.TaskNo)
	if err != nil || view.DesignProgress == nil || view.DesignProgress.BatchToken != after.batchToken() || view.DesignProgress.Items[2].Status != "pending" {
		t.Fatalf("cancelled plan not editable on phone: %+v %v", view.DesignProgress, err)
	}
	in.ClientRequestID = "new_click_2"
	if _, err = svc.Create(ctx, 1, in); !errors.Is(err, model.ErrAgentRunConflict) {
		t.Fatal("old token accepted", err)
	}
	in.Prompt = "按计划出图 " + after.batchToken() + " D1P1R2"
	if _, err = svc.Create(ctx, 1, in); err != nil {
		t.Fatal("could not select another item", err)
	}
}

func TestMobileBatchModelOnlySeesOrderedWorkWithoutReceipt(t *testing.T) {
	token := strings.Repeat("a", 32)
	cmd := "按计划出图 " + token + " D1P1R2 D1P1"
	messages, text, err := runInitialInput(&RunExecutionContext{Prompt: cmd, History: []RunHistoryMessage{{Role: "user", Text: cmd}}})
	if err != nil || len(messages) != 1 || strings.Contains(string(messages[0])+text, token) || !strings.Contains(text, "D1P1R2、D1P1") {
		t.Fatal("opaque confirmation leaked to model or target order lost")
	}
	g := &designGoal{Version: 1, LastRun: 2, BatchRun: 2, OrderedBatch: true, BatchTargets: []string{"D1P1R2", "D1P1"}, Quote: designQuote{ApprovedRun: 2}, Items: []DesignTarget{{ID: "D1P1", Kind: "color_plan"}, {ID: "D1P1R2", Kind: "room_render"}}}
	x := &runProcessorExecution{design: g, lease: &runProcessorLease{}, state: &RunExecutionContext{}}
	x.lease.claim.Run.ID = 2
	if readout := x.designReadout(&model.AgentTaskState{}); strings.Contains(readout, "选择下一批") || !strings.Contains(readout, "已确认") {
		t.Fatalf("ambiguous execution guidance: %s", readout)
	}
}
