package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"service/model"
)

func TestDesignExplicitlyExcludedAlternatePage(t *testing.T) {
	source := readDocumentSource{AttachmentID: "plan", TotalPages: 5}
	var pages []designPage
	for i, floor := range []string{"一层", "二层", "二层", "三层", "四层"} {
		p := designFixturePage(i+1, floor, 1)
		p.Source = source.AttachmentID
		source.Pages = append(source.Pages, readDocumentSourcePage{Page: p.Page, Reference: p.Reference})
		pages = append(pages, p)
	}
	state := func(pp []designPage) *model.AgentTaskState {
		raw, err := json.Marshal(map[string]any{"sources": []readDocumentSource{source}, "pages": pp})
		if err != nil {
			t.Fatal(err)
		}
		return &model.AgentTaskState{Plan: raw}
	}
	remaining := []designPage{pages[0], pages[1], pages[3], pages[4]}
	goal := designGoal{Version: 1, Sources: []string{source.AttachmentID}, Intent: model.AgentIntentPlan{Workflow: "design_document", Scope: "all", ExpectedOutput: "pdf"}}
	for _, prompt := range []string{"二层选第2页，排除第3页。做成一套方案册。", "设计四层，不要第 3 页。", "排除第3页"} {
		g := goal
		s := state(remaining)
		if note, err := g.refreshSelection(s, prompt); err != nil || note != "" || len(g.Items) != 8 {
			t.Fatalf("exclusion %s: %d %s %v", prompt, len(g.Items), note, err)
		}
		if err := g.store(s); err != nil {
			t.Fatal(err)
		}
		saved, err := loadDesignGoal(s)
		if err != nil {
			t.Fatal(err)
		}
		pp, note, err := saved.designPages(state(pages))
		if err != nil || note != "" || len(pp) != 4 || pp[1].Page != 2 || pp[2].Page != 4 {
			t.Fatalf("saved exclusions lost when page later recognized: %d %s %v", len(pp), note, err)
		}
		if _, note, err := saved.designPages(state(remaining[:3])); err != nil || !strings.Contains(note, "5/5") {
			t.Fatalf("missing required page: %s %v", note, err)
		}
	}
	for _, prompt := range []string{"请检查是否需要排除第3页。", "不要第3页的效果图", "排除第0页", "排除第-3页", "排除第3页吗？", "不要排除第3页"} {
		g := goal
		if note, err := g.refreshSelection(state(remaining), prompt); err != nil || !strings.Contains(note, "3/5") || len(g.Items) != 0 {
			t.Fatalf("unsafe skip %s: %s %v", prompt, note, err)
		}
	}
	if !designCommand("排除第3页") || designCommand("排除第3页吗") {
		t.Fatal("standalone command required for resuming an incomplete choice")
	}
}

func TestDesignSelectNumberedScopeWithoutPlannerOrReviewCharges(t *testing.T) {
	f, tasks, _ := publicationTurn(t, "design_document", "选择 D1P1 D1P1R1", false)
	g, err := loadDesignGoal(tasks.state)
	if err != nil {
		t.Fatal(err)
	}
	p := designFixturePage(1, "一层", 1)
	p.Source = g.Sources[0]
	p.ReviewSpaces = []analyzePlanRoom{{Name: "岛台", Category: "other"}}
	g.Items, g.PageAssets = nil, nil
	source := readDocumentSource{AttachmentID: p.Source, TotalPages: 1, Pages: []readDocumentSourcePage{{Page: 1, Reference: p.Reference}}}
	tasks.state.Plan, err = json.Marshal(map[string]any{"sources": []readDocumentSource{source}, "pages": []designPage{p}})
	if err != nil {
		t.Fatal(err)
	}
	if note, err := g.refreshSelection(tasks.state, "设计整套方案册"); err != nil || note != "" || len(g.Review) != 1 {
		t.Fatalf("review missing: %s %v", note, err)
	}
	g.refreshQuote(5, "", 7)
	if token, _, _ := g.fullBatchOffer(); token != "" {
		t.Fatal("review not resolved before explicit selection")
	}
	if err := g.store(tasks.state); err != nil {
		t.Fatal(err)
	}
	f.responder.fn = func(_ context.Context, _ ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		t.Errorf("a numbered selection should not request model inference")
		return processorTestResult(n, "invalid"), nil
	}
	designTestRun(t, f)
	g, err = loadDesignGoal(tasks.state)
	token, items, amount := g.fullBatchOffer()
	if err != nil || token == "" || strings.Join(items, ",") != "D1P1,D1P1R1" || amount != 10 || g.allowsDrawing(8) || len(g.Review) != 0 {
		t.Fatalf("review resolution: items=%v review=%v amount=%d note=%s err=%v", items, g.Review, amount, g.Note, err)
	}
}

func TestFloorPlanCountConflictListsAllOptionsWithoutOrdering(t *testing.T) {
	count := int64(4)
	g := designGoal{Intent: model.AgentIntentPlan{Workflow: "floorplan_color", Scope: "selected", ExpectedOutput: "pdf", ExpectedCount: &count, Target: "先核对四层彩平再生成一份逐层对比 PDF"}}
	pages := []designPage{designFixturePage(1, "一层", 0), designFixturePage(2, "二层", 0), designFixturePage(4, "三层", 0), designFixturePage(5, "四层", 0)}
	items, note := g.selectTargets(pages)
	if len(items) != 0 || !strings.Contains(note, "D1P1 一层") || !strings.Contains(note, "D1P5 四层") {
		t.Fatalf("ambiguous count should show all choices: %s", note)
	}
	count = 1
	items, note = g.selectTargets(pages)
	if len(items) != 1 || items[0].ID != "D1P5" || note != "" {
		t.Fatalf("one floor requested: %+v %q", items, note)
	}
}
