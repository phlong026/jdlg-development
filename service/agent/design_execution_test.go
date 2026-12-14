package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"service/model"
)

func designFixturePage(page int, floor string, rooms int) designPage {
	names := make([]analyzePlanRoom, rooms)
	for i := range names {
		names[i] = analyzePlanRoom{Name: fmt.Sprintf("房间%d", i+1), Category: "bedroom", BBox: analyzePlanBox{X: 2, Y: 3, Width: 10, Height: 12}}
	}
	return designPage{Page: page, FloorName: floor, Spaces: names, Reference: imageToolInternalRef(7, 3, byte(page))}
}

func TestDesignQuoteRequiresRealFloorChoiceAndAllRooms(t *testing.T) {
	pages := []designPage{designFixturePage(1, "一层", 6), designFixturePage(2, "二层", 7), designFixturePage(3, "二层", 7), designFixturePage(4, "三层", 6), designFixturePage(5, "四层", 4)}
	goal := designGoal{Version: 21, Intent: model.AgentIntentPlan{Workflow: "design_document", Scope: "all", Target: "全套方案"}}
	targets, message := goal.selectTargets(pages)
	if len(targets) != 0 || !strings.Contains(message, "二层") || !strings.Contains(message, "第3页") {
		t.Fatalf("unresolved floor: %+v %s", targets, message)
	}
	goal.Choices = []string{pages[2].key()}
	targets, message = goal.selectTargets(pages)
	if message != "" || len(targets) != 27 {
		t.Fatalf("targets=%d msg=%s", len(targets), message)
	}
	seen := map[string]bool{}
	for _, target := range targets {
		if target.Page == 2 || seen[target.ID] {
			t.Fatal("duplicated floor or room", target)
		}
		seen[target.ID] = true
	}
	if targets[0].Kind != "color_plan" || targets[3].Kind != "color_plan" || targets[4].Kind != "room_render" {
		t.Fatalf("unexpected order: %+v", targets[:5])
	}
}
func TestDesignBudgetBindsSelectionAndDisallowsFutureRounds(t *testing.T) {
	goal := designGoal{Version: 3, Intent: model.AgentIntentPlan{Workflow: "floorplan_color", Scope: "all"}}
	pages := []designPage{designFixturePage(1, "一层", 1), designFixturePage(2, "二层", 1), designFixturePage(3, "三层", 1), designFixturePage(4, "四层", 1)}
	targets, _ := goal.selectTargets(pages)
	goal.Items = targets
	goal.refreshQuote(9, "style-1", 11)
	if goal.allowsDrawing(11) {
		t.Fatal("draw before quote approval")
	}
	code := goal.Quote.Code
	if !strings.Contains(goal.statusText(), "D1P4 四层彩平") {
		t.Fatal("the user needs an item identifier to narrow the quoted scope", goal.statusText())
	}
	if goal.authorize("确认报价 "+code, 11, nil) || goal.authorize("继续", 12, nil) {
		t.Fatal("early or generic consent")
	}
	if !goal.authorize("确认报价 "+code, 12, nil) || !goal.allowsDrawing(12) {
		t.Fatal("explicit quote not accepted")
	}
	for i := 0; i < 3; i++ {
		x := &goal.Items[i]
		x.ArtifactID = "art_" + strings.Repeat(fmt.Sprint(i+1), 32)
		x.RunID = 12
	}
	if goal.allowsDrawing(12) || goal.allowsDrawing(13) {
		t.Fatal("drew beyond batch or without next user turn")
	}
	if !goal.authorize("继续", 13, nil) || !goal.allowsDrawing(13) {
		t.Fatal("cannot continue")
	}
	goal.refreshQuote(10, "style-1", 13)
	if goal.allowsDrawing(13) || goal.Quote.Code == code {
		t.Fatal("changed price reused old consent")
	}
}
func TestDesignSelectedFloorIgnoresOtherFloorVersionsAndRooms(t *testing.T) {
	pages := []designPage{designFixturePage(1, "一层", 1), designFixturePage(2, "二层", 1), designFixturePage(3, "二层", 1)}
	g := designGoal{Intent: model.AgentIntentPlan{Workflow: "floorplan_color", Scope: "single", Target: "只做一层彩平"}}
	items, msg := g.selectTargets(pages)
	if msg != "" || len(items) != 1 || items[0].ID != "D1P1" {
		t.Fatalf("wanted only first floor: %v %s", items, msg)
	}
	g.Intent.Workflow = "room_render"
	g.Intent.Target = "一层的房间1"
	items, msg = g.selectTargets(pages)
	if msg != "" || len(items) != 1 || items[0].ID != "D1P1R1" {
		t.Fatalf("floor-scoped room: %v %s", items, msg)
	}
}

func TestDesignQuoteChangesWhenPageContentChanges(t *testing.T) {
	g := designGoal{Version: 1, Intent: model.AgentIntentPlan{Workflow: "floorplan_color", Scope: "all"}}
	page := designFixturePage(1, "一层", 1)
	g.Items, _ = g.selectTargets([]designPage{page})
	g.refreshQuote(5, "style", 1)
	before := g.Quote.Code
	page.Reference = imageToolInternalRef(7, 3, 2)
	g.Items, _ = g.selectTargets([]designPage{page})
	g.refreshQuote(5, "style", 2)
	if g.Quote.Code == before || g.Quote.ApprovedRun != 0 {
		t.Fatal("new source reused prior consent")
	}
}

func TestDesignSelectedRoomsNeverExpandAcrossFloors(t *testing.T) {
	p1, p2 := designFixturePage(1, "一层", 2), designFixturePage(2, "二层", 1)
	p1.Spaces[0].Name, p1.Spaces[1].Name, p2.Spaces[0].Name = "客厅", "主卧", "主卧"
	n := int64(2)
	g := designGoal{Intent: model.AgentIntentPlan{Workflow: "room_render", Scope: "selected", Target: "只做一层客厅和二层主卧", ExpectedCount: &n}}
	items, note := g.selectTargets([]designPage{p1, p2})
	if (len(items) > 0 || note == "") && (len(items) != 2 || items[0].ID != "D1P1R1" || items[1].ID != "D1P2R1") {
		t.Fatal("scope expanded", items, note)
	}
	g.Intent = model.AgentIntentPlan{Workflow: "floorplan_color", Scope: "single", Target: "地下一层彩平"}
	p2.FloorName = "地下一层"
	items, note = g.selectTargets([]designPage{p1, p2})
	if len(items) != 1 || items[0].ID != "D1P2" || note != "" {
		t.Fatal("basement confused with first floor", items, note)
	}
}
func TestDesignBookletCapacityCheckedBeforePricing(t *testing.T) {
	g := designGoal{Intent: model.AgentIntentPlan{Workflow: "design_document", Scope: "all"}}
	items, _ := g.selectTargets([]designPage{designFixturePage(1, "一层", 38)})
	if note := g.capacityNote(items); note == "" {
		t.Fatal("promised a booklet above renderer section limit")
	}
	items, _ = g.selectTargets([]designPage{designFixturePage(1, "一层", 23)})
	if note := g.capacityNote(items); note != "" {
		t.Fatal(note)
	}
}

func TestDesignResumeUsesQuotedPageAndRoomAfterReadOnlyAnalysis(t *testing.T) {
	ctx := context.Background()
	page := designFixturePage(1, "一层", 1)
	page.Source = "existing-pdf"
	source := readDocumentSource{AttachmentID: page.Source, TotalPages: 1, Pages: []readDocumentSourcePage{{Page: 1, Reference: page.Reference}}}
	makePlan := func(p designPage) json.RawMessage {
		b, err := json.Marshal(map[string]any{"pages": []designPage{p}, "sources": []readDocumentSource{source}})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	task := &model.AgentTaskState{Plan: makePlan(page)}
	g := designGoal{Version: 5, LastRun: 5, Sources: []string{page.Source}, Intent: model.AgentIntentPlan{Action: "generate", Workflow: "room_render", Scope: "all"}}
	if err := g.store(task); err != nil {
		t.Fatal(err)
	}
	store := &taskStateFake{state: task}
	x := &runProcessorExecution{p: &RunProcessor{Tasks: store, DesignPrice: func(context.Context, string) (int64, error) { return 5, nil }}, lease: &runProcessorLease{}, state: &RunExecutionContext{DesignPolicy: true, DesignVersion: 5}}
	x.lease.claim.Run.ID = 5
	if err := x.refreshDesign(ctx); err != nil {
		t.Fatal(err)
	}
	code := x.design.Quote.Code
	box := page.Spaces[0].BBox
	page.Spaces[0].BBox.X += 10
	page.Spaces[0].Name = "重新识别的其他空间"
	task.Plan = makePlan(page)
	x.state.Prompt = "继续出图"
	x.lease.claim.Run.ID = 8
	if err := x.refreshDesign(ctx); err != nil {
		t.Fatal(err)
	}
	if x.design.Quote.Code != code || x.design.Items[0].Label != "一层·房间1" {
		t.Fatalf("read-only analysis changed paid selection: %+v", x.design.Items[0])
	}
	in := &ToolInvocation{Tasks: store, TaskClaim: x.taskClaim(), Claim: x.lease.claim, ExecutionID: "test-run-target", Call: ToolCall{Name: "generate_image", Arguments: json.RawMessage(`{"step_name":"D1P1R1","purpose":"room_render","generate_count":1}`)}}
	target, err := x.claimDesignTarget(ctx, in)
	if err != nil || target.Box != box || target.Reference != source.Pages[0].Reference {
		t.Fatalf("claim changed crop or source: %+v %v", target, err)
	}

	x.state.Prompt = "选择 D1P99"
	x.lease.claim.Run.ID++
	if err := x.refreshDesign(ctx); err != nil || x.design.Note == "" {
		t.Fatal("invalid scope must ask for a selection", err)
	}
	x.lease.claim.Run.ID++
	x.state.Prompt = "继续出图"
	if err := x.refreshDesign(ctx); err != nil || x.design.Note == "" {
		t.Fatal("resumed a disputed scope without resolving it", err)
	}
}

func TestDesignAsksForMissingReusedStyleBeforeDrawing(t *testing.T) {
	ctx := context.Background()
	p := designFixturePage(1, "一层", 1)
	g := designGoal{Version: 1, Intent: model.AgentIntentPlan{Action: "generate", Workflow: "room_render", Scope: "all", ReuseStyle: true}}
	g.Items, _ = g.selectTargets([]designPage{p})
	g.PageAssets = map[string]model.AgentInternalObject{p.key(): p.Reference}
	s := &model.AgentTaskState{}
	if err := g.store(s); err != nil {
		t.Fatal(err)
	}
	x := &runProcessorExecution{p: &RunProcessor{Tasks: &taskStateFake{state: s}, DesignPrice: func(context.Context, string) (int64, error) { return 5, nil }}, lease: &runProcessorLease{}, state: &RunExecutionContext{DesignPolicy: true, DesignVersion: 1}}
	x.lease.claim.Run.ID = 1
	if err := x.refreshDesign(ctx); err != nil {
		t.Fatal(err)
	}
	if x.design.Quote.Code != "" || !strings.Contains(x.design.Note, "风格") {
		t.Fatal("charged with missing saved style", x.design.Note)
	}
	x.state.Prompt = "风格 新宋式"
	x.lease.claim.Run.ID = 2
	plan, err := x.designIntent(ctx, model.AgentIntentPlan{})
	if err != nil || plan.Style != "新宋式" || plan.ReuseStyle || plan.Workflow != "room_render" {
		t.Fatal("style reply failed to resume the plan", plan, err)
	}
	if err := x.startDesign(ctx, &model.AgentIntentRecord{Decision: "execute", Plan: plan}); err != nil {
		t.Fatal(err)
	}
	if err := x.refreshDesign(ctx); err != nil || x.design.Intent.Style != "新宋式" || x.design.Note != "需要先生成项目风格卡：新宋式" || x.design.Quote.Code != "" {
		t.Fatal("must prepare the named style before pricing", x.design, err)
	}
}

func TestDesignGenericContinueAfterAnotherTopicCannotSpend(t *testing.T) {
	ctx := context.Background()
	s := &model.AgentTaskState{}
	old := model.AgentIntentPlan{Action: "generate", Workflow: "room_render", Scope: "all"}
	g := designGoal{Version: 5, LastRun: 5, Intent: old}
	if err := g.store(s); err != nil {
		t.Fatal(err)
	}
	x := &runProcessorExecution{p: &RunProcessor{Tasks: &taskStateFake{state: s}}, lease: &runProcessorLease{}, state: &RunExecutionContext{DesignPolicy: true, PreviousRunID: 8, Prompt: "继续"}}
	x.lease.claim.Run.ID = 9
	p, err := x.designIntent(ctx, old)
	if err != nil || p.Action != "analyze" || x.state.DesignVersion != 0 {
		t.Fatal("generic continue authorized old design", p, err)
	}
	x.state.Prompt = "继续出图"
	p, err = x.designIntent(ctx, p)
	if err != nil || p.Workflow != "room_render" || x.state.DesignVersion != 5 {
		t.Fatal("explicit resume lost goal", p, err)
	}
}

func TestDesignResumeReadsCompletedTargetsAndOnlyClaimsMissingWork(t *testing.T) {
	page := designFixturePage(1, "一层", 3)
	goal := designGoal{Version: 5, LastRun: 11, Intent: model.AgentIntentPlan{Action: "generate", Workflow: "design_document", Scope: "all"}}
	goal.Items, _ = goal.selectTargets([]designPage{page})
	goal.Quote = designQuote{Code: "quoted", Unit: 5, IssuedRun: 5, ApprovedRun: 6}
	for index := 0; index < 2; index++ {
		goal.Items[index].ArtifactID = "art_" + strings.Repeat(fmt.Sprint(index+1), 32)
		goal.Items[index].RunID = 10
	}
	state := &model.AgentTaskState{}
	if err := goal.store(state); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadDesignGoal(state)
	if err != nil || !loaded.authorize("继续", 12, nil) {
		t.Fatal("saved goal could not resume", err)
	}
	want := []string{loaded.Items[2].ID, loaded.Items[3].ID}
	if !reflect.DeepEqual(loaded.BatchTargets, want) || loaded.Attempts != 0 {
		t.Fatalf("resume selected completed work again: got=%v want=%v", loaded.BatchTargets, want)
	}
	raw := string(taskProgressInput(state))
	for _, value := range []string{`\"completed\":2`, `\"total\":4`, loaded.Items[2].ID, loaded.Items[3].ID} {
		if !strings.Contains(raw, value) {
			t.Fatalf("saved progress omitted %s: %s", value, raw)
		}
	}
}

func TestDesignCompletedArtifactSettlementRetriesFromRecordedOutput(t *testing.T) {
	target := DesignTarget{ID: "D1P1", Kind: "color_plan", Label: "一层彩平", ExecutionID: "tool_fixture", RunID: 12}
	goal := designGoal{Version: 5, Items: []DesignTarget{target}}
	state := &model.AgentTaskState{}
	if err := goal.store(state); err != nil {
		t.Fatal(err)
	}
	tasks := &taskStateFake{state: state, failUpdates: 1}
	x := &runProcessorExecution{p: &RunProcessor{Tasks: tasks}, lease: &runProcessorLease{}, state: &RunExecutionContext{DesignVersion: 5}}
	x.lease.claim.Run.ID, x.lease.claim.Run.UserID, x.lease.claim.Run.ConversationID = 12, 1, 2
	in := ToolInvocation{ExecutionID: target.ExecutionID, Call: ToolCall{Name: "generate_image"}, DesignTarget: &target}
	out := ToolOutcome{Status: "completed", Output: json.RawMessage(`{"images":[{"artifact_id":"art_11111111111111111111111111111111"}]}`)}
	if err := x.settleDesign(context.Background(), in, out); err == nil {
		t.Fatal("fixture did not interrupt artifact settlement")
	}
	before, _ := loadDesignGoal(tasks.state)
	if before.Items[0].ArtifactID != "" {
		t.Fatal("failed settlement published partial progress")
	}
	if err := x.settleDesign(context.Background(), in, out); err != nil {
		t.Fatal("recorded artifact could not be settled after recovery", err)
	}
	after, _ := loadDesignGoal(tasks.state)
	if after.Items[0].ArtifactID != "art_11111111111111111111111111111111" || after.Items[0].ExecutionID != target.ExecutionID {
		t.Fatalf("recovery lost artifact identity: %+v", after.Items[0])
	}
}

func TestDesignQuoteIdentifiesTwoRoomsWithSameName(t *testing.T) {
	p := designFixturePage(1, "三层", 4)
	p.Spaces[0].Name = "私卫"
	p.Spaces[1].Name = "私卫"
	g := designGoal{Version: 1, Intent: model.AgentIntentPlan{Workflow: "room_render", Scope: "all"}}
	g.Items, _ = g.selectTargets([]designPage{p})
	g.refreshQuote(3, "", 3)
	text := g.statusText()
	if !strings.Contains(text, "D1P1R1 三层·私卫") || !strings.Contains(text, "D1P1R2 三层·私卫") {
		t.Fatal("same-name rooms have no visible selection handle", text)
	}
}

func TestDesignReviewCandidatesRequireUserScopeAndRequote(t *testing.T) {
	p := designFixturePage(1, "一层", 1)
	p.ReviewSpaces = []analyzePlanRoom{{Category: "entrance_hall", BBox: analyzePlanBox{X: 1, Y: 2, Width: 10, Height: 10}}}
	g := designGoal{Version: 1, Intent: model.AgentIntentPlan{Workflow: "room_render", Scope: "all"}}
	g.Items, _ = g.selectTargets([]designPage{p})
	g.refreshQuote(5, "style", 1)
	if len(g.Items) != 1 || !strings.Contains(g.statusText(), "D1P1R2") || g.Quote.ApprovedRun != 0 {
		t.Fatal("unconfirmed room charged or hidden", g)
	}
	before := g.Quote.Code
	if !g.selectionCommand("纳入 D1P1R2", []designPage{p}) {
		t.Fatal("candidate unavailable")
	}
	g.Items, _ = g.selectTargets([]designPage{p})
	g.refreshQuote(5, "style", 2)
	if len(g.Items) != 2 || before == g.Quote.Code || g.Quote.ApprovedRun != 0 || len(g.Review) != 0 {
		t.Fatal("included room requires fresh quote", g)
	}
}

func TestSavedRoomExplanationReplacesOnlyItsOwnTarget(t *testing.T) {
	store := &taskStateFake{}
	tool := NewSaveSectionTool()
	save := func(title, body string) {
		args, _ := json.Marshal(map[string]string{"kind": "room_note", "title": title, "content": body})
		_, err := tool.Advance(context.Background(), saveSectionInv(args, store))
		if err != nil {
			t.Fatal(err)
		}
	}
	save("D1P1R1 一层·主卧", "旧说明")
	save("D1P2R1 二层·主卧", "二层说明")
	save("D1P1R1 一层·主卧室", "一层新说明")
	state, err := store.Load(context.Background(), 1, 1)
	if err != nil || strings.Contains(string(state.Document), "旧说明") || !strings.Contains(string(state.Document), "二层说明") {
		t.Fatalf("room update %s, %v", state.Document, err)
	}
}

func TestDesignCompletionChecksEveryRoomAndCurrentDocument(t *testing.T) {
	goal := designGoal{Version: 1, Intent: model.AgentIntentPlan{Workflow: "design_document", Scope: "all"}, Items: []DesignTarget{{ID: "P1", Kind: "color_plan", Label: "一层", ArtifactID: "art_" + strings.Repeat("1", 32)}, {ID: "P1R1", Kind: "room_render", Label: "一层主人房"}}}
	state := &model.AgentTaskState{}
	state.Goal, _ = json.Marshal(goal)
	if _, err := filterDesignDocumentState(state); err == nil {
		t.Fatal("published with a missing room")
	}
	if s := goal.statusText(); !strings.Contains(s, "一层主人房") {
		t.Fatal("missing room not reported", s)
	}
}
