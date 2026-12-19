package agent

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"

	"service/model"
)

func TestDesignBatchFreezesOnlyApprovedImages(t *testing.T) {
	for _, workflow := range []string{"design_document", "floorplan_color"} {
		t.Run(workflow, func(t *testing.T) {
			one := int64(1)
			g := designGoal{Version: 5, LastRun: 5, DrawScene: "ai_draw_single", Intent: model.AgentIntentPlan{
				Domain: "architecture", Action: "generate", Scope: "all", Workflow: workflow, ExpectedOutput: "pdf", ExpectedCount: &one,
			}}
			g.PageAssets = map[string]model.AgentInternalObject{}
			for i := 1; i <= 6; i++ {
				page := designFixturePage(i, fmt.Sprintf("%d层", i), 0)
				g.PageAssets[page.key()] = page.Reference
				g.Items = append(g.Items, DesignTarget{ID: page.key(), Kind: "color_plan", Page: i})
			}
			g.Items[1].ExecutionID = "unknown"
			g.refreshQuote(8, fmt.Sprintf("%x", sha256.Sum256(nil))[:16], 5)
			store := &taskStateFake{state: &model.AgentTaskState{}}
			if err := g.store(store.state); err != nil {
				t.Fatal(err)
			}
			for _, ids := range []string{"D1P3", "D1P5 D1P3", "D1P1 D1P4 D1P6"} {
				var chosen designGoal
				_, record, err := chosen.prepareMobileBatch("按计划出图 "+g.batchToken()+" "+ids, 5, 6, store.state.Goal)
				if err != nil || record.Plan.ExpectedCount == nil || *record.Plan.ExpectedCount != int64(len(strings.Fields(ids))) ||
					*chosen.Intent.ExpectedCount != 1 || !slices.Equal(chosen.BatchTargets, strings.Fields(ids)) {
					t.Errorf("wrong frozen count for selection %s: %+v %v", ids, record, err)
				}
			}
			x := &runProcessorExecution{p: &RunProcessor{Tasks: store, DesignPrice: func(context.Context, string) (int64, error) { return 8, nil }},
				lease: &runProcessorLease{}, state: &RunExecutionContext{DesignPolicy: true}}
			ctx := context.Background()
			for i, prompt := range []string{"确认报价 " + g.Quote.Code, "继续出图"} {
				run := int64(6 + i)
				x.lease.claim.Run.ID, x.state.PreviousRunID, x.state.Prompt = run, run-1, prompt
				plan, err := x.designIntent(ctx, model.AgentIntentPlan{Domain: "architecture"})
				if err != nil {
					t.Fatal(err)
				}
				prior, err := loadDesignGoal(store.state)
				if err != nil || prior.BatchRun == run {
					t.Fatal("preview granted spending before quote refresh", err)
				}
				if err = x.startDesign(ctx, &model.AgentIntentRecord{Decision: "execute", Plan: plan}); err != nil {
					t.Fatal(err)
				}
				if err = x.refreshDesign(ctx); err != nil {
					t.Fatal(err)
				}
				want := [][]string{{"D1P1", "D1P3", "D1P4"}, {"D1P5", "D1P6"}}[i]
				if !slices.Equal(x.design.BatchTargets, want) || plan.ExpectedCount == nil || *plan.ExpectedCount != int64(len(want)) || *x.design.Intent.ExpectedCount != 1 {
					t.Errorf("%s: ceiling=%v targets=%v want=%v", prompt, plan.ExpectedCount, x.design.BatchTargets, want)
				}
				for j := range x.design.Items {
					if slices.Contains(want, x.design.Items[j].ID) {
						x.design.Items[j].ArtifactID = "done"
					}
				}
				if err := x.design.store(store.state); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestDesignSelectedFloorsNeverOmitAllRooms(t *testing.T) {
	pages := []designPage{designFixturePage(1, "一层", 1), designFixturePage(2, "二层", 1), designFixturePage(3, "三层", 1)}
	one := int64(1)
	g := designGoal{Intent: model.AgentIntentPlan{Workflow: "design_document", Scope: "selected", Target: "一层和三层的全部房间", ExpectedOutput: "pdf", ExpectedCount: &one}}
	items, note := g.selectTargets(pages)
	if len(items) != 0 || !strings.Contains(note, "选择") || !strings.Contains(note, "D1P1R1") || !strings.Contains(note, "D1P3R1") || strings.Contains(note, "D1P2") {
		t.Fatalf("partial design accepted or wrong choice list: %v %s", items, note)
	}
	g.Intent.Target = "一层的全部房间，包括房间1"
	if partial, msg := g.selectTargets([]designPage{designFixturePage(1, "一层", 2)}); len(partial) != 0 || !strings.Contains(msg, "D1P1R2") {
		t.Fatalf("example room hid other requested rooms: %v %s", partial, msg)
	}
	g.Intent.Target = "一层和三层的全部房间"
	if !g.selectionCommand("选择 D1P1 D1P3 D1P1R1 D1P3R1", pages) {
		t.Fatal("could not confirm explicit selection")
	}
	if items, note = g.selectTargets(pages); note != "" || len(items) != 4 {
		t.Fatalf("explicit scope lost: %v %s", items, note)
	}
	g.Selection = nil
	g.Intent.Workflow, g.Intent.Target = "floorplan_color", "一层和三层彩平对照"
	if items, note = g.selectTargets(pages); note != "" || len(items) != 2 || items[0].ID != "D1P1" || items[1].ID != "D1P3" {
		t.Fatalf("comparison expanded into room rendering: %v %s", items, note)
	}
}

func TestDesignManualBatchCannotRaiseImageCountOrAuthorizeContinuation(t *testing.T) {
	one := int64(1)
	g := designGoal{Version: 5, LastRun: 5, Intent: model.AgentIntentPlan{
		Domain: "architecture", Action: "generate", Scope: "selected", Workflow: "room_render", ExpectedOutput: "image", ExpectedCount: &one,
	}, Items: []DesignTarget{{ID: "D1P1R1"}, {ID: "D1P1R2"}}}
	g.refreshQuote(8, "style", 5)
	if err := g.approveBatch("按计划出图 "+g.batchToken()+" D1P1R1 D1P1R2", 5, 6); err != nil {
		t.Fatal(err)
	}
	_, record, err := g.mobileBatchRecord()
	if err != nil || record.Plan.ExpectedCount == nil || *record.Plan.ExpectedCount != 1 || g.authorize("继续出图", 7, nil) {
		t.Fatal("manual drawing exceeded the original image ceiling or continued automatically", err)
	}
}
