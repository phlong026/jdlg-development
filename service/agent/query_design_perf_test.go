package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"service/model"
)

// A completed planning turn awaiting the owner's choice. Serve the same
// immutable repository row on each read, including a PDF attachment.
func pendingPlanSnapshot(tb testing.TB, floors, rooms int) (*QueryService, *model.AgentRunSnapshotRecord, designGoal, *querySignerFixture) {
	tb.Helper()
	service, repo, signer, _ := queryFixture()
	service.PlanReviewEnabled = true
	record := repo.snapshot
	record.Run.IsCurrent = true
	record.Artifacts = nil
	intent := model.AgentIntentRecord{Version: 1, Decision: "execute", Plan: model.AgentIntentPlan{
		Domain: "architecture", Action: "generate", Workflow: "design_document", Scope: "all", ExpectedOutput: "pdf",
	}}
	source := record.Attachments[0].AttachmentNo
	g := designGoal{Version: record.Run.ID, LastRun: record.Run.ID, Intent: intent.Plan, Sources: []string{source}}
	for page := 1; page <= floors; page++ {
		g.Items = append(g.Items, DesignTarget{ID: fmt.Sprintf("D1P%d", page), Kind: "color_plan",
			Label: fmt.Sprintf("%d层彩平", page), Source: source, Page: page, InputHash: fmt.Sprintf("%032x", page)})
	}
	for i := 0; i < rooms; i++ {
		page, room := i%floors+1, i/floors+1
		g.Items = append(g.Items, DesignTarget{ID: fmt.Sprintf("D1P%dR%d", page, room), Kind: "room_render",
			Label: fmt.Sprintf("%d层·卧室%d", page, room), Source: source, Page: page, Room: room,
			RoomBox: &analyzePlanBox{X: 10, Y: 20, Width: 30, Height: 40}, InputHash: fmt.Sprintf("%032x", floors+i+1)})
	}
	g.refreshQuote(20, "style", record.Run.ID)
	brief, err := json.Marshal(intent)
	if err != nil {
		tb.Fatal(err)
	}
	record.Run.DesignBriefJSON = string(brief)
	record.DesignGoal, err = json.Marshal(g)
	if err != nil {
		tb.Fatal(err)
	}
	return service, record, g, signer
}

func TestPlanSnapshotOffersMatchCurrentGoal(t *testing.T) {
	service, record, g, _ := pendingPlanSnapshot(t, 4, 23)
	original := g.batchToken()
	for _, state := range []string{"pending", "changed", "uncertain", "unknown", "invalid"} {
		switch state {
		case "changed":
			g.Items[4].Label = "1层·接待区"
			g.refreshQuote(21, "style", record.Run.ID)
		case "uncertain":
			g.Review = []designCandidate{{ID: "D1P1R7", Label: "1层·门厅"}}
		case "unknown":
			g.Review = nil
			record.Run.UsageUnknown = true
		case "invalid":
			record.Run.UsageUnknown = false
			g.Quote.Code = ""
		}
		p := queryDesignRun(t, service, record, g).DesignProgress
		if p == nil || p.Total != 27 || p.BatchToken != g.batchToken() {
			t.Fatalf("%s: wrong count or stale quote", state)
		}
		if state == "changed" && p.BatchToken == original {
			t.Fatal("snapshot reused a previous revision")
		}
		review := !record.Run.UsageUnknown && g.canReviewPlan()
		token, ids, amount := g.fullBatchOffer()
		if record.Run.UsageUnknown {
			token, ids, amount = "", nil, 0
		}
		if p.CanReviewPlan != review || p.FullBatchToken != token || p.FullBatchCount != len(ids) || p.FullBatchMaxStones != amount {
			t.Fatalf("%s: snapshot differs from current validation", state)
		}
		wantReview := state == "pending" || state == "changed" || state == "uncertain"
		if p.CanReviewPlan != wantReview || (p.BatchToken == "") != (state == "invalid") {
			t.Fatalf("%s: incorrect review or batch eligibility", state)
		}
		if state == "pending" || state == "changed" {
			if p.FullBatchToken == "" || p.FullBatchCount != 27 || p.FullBatchMaxStones != 27*g.Quote.Unit {
				t.Fatalf("%s: expected a complete, current offer", state)
			}
		} else if p.FullBatchToken != "" || p.FullBatchCount != 0 || p.FullBatchMaxStones != 0 {
			t.Fatalf("%s: retained an obsolete full offer", state)
		}
	}
}

func BenchmarkAgentPendingPlanSnapshot(b *testing.B) {
	for _, size := range []struct{ floors, rooms int }{{1, 5}, {4, 23}, {6, 37}} {
		b.Run(fmt.Sprintf("%df_%dr", size.floors, size.rooms), func(b *testing.B) {
			service, record, _, signer := pendingPlanSnapshot(b, size.floors, size.rooms)
			ctx := context.Background()
			b.ReportAllocs()
			for b.Loop() {
				signer.keys = signer.keys[:0]
				v, err := service.RunSnapshot(ctx, record.Run.UserID, record.Run.TaskNo)
				if err != nil || v.DesignProgress == nil || !v.DesignProgress.CanReviewPlan ||
					v.DesignProgress.FullBatchCount != size.floors+size.rooms || len(signer.keys) != 1 {
					b.Fatalf("unexpected planning snapshot: %v", err)
				}
			}
		})
	}
}

// Keep the whole snapshot path under the measured preallocation budget,
// including strict decoding, source checks, signing and quote recomputation.
func TestPlanSnapshotAllocationAndSourceBinding(t *testing.T) {
	service, record, goal, _ := pendingPlanSnapshot(t, 6, 37)
	token := goal.batchToken()
	n := testing.AllocsPerRun(20, func() {
		view, err := service.RunSnapshot(context.Background(), record.Run.UserID, record.Run.TaskNo)
		if err != nil || view.DesignProgress == nil || view.DesignProgress.Total != 43 || view.DesignProgress.BatchToken != token {
			t.Fatalf("invalid offer %v", err)
		}
	})
	if n > 840 {
		t.Errorf("6 floors: %.0f allocations, budget 840", n)
	}
	for _, change := range []func(*DesignTarget){
		func(d *DesignTarget) { d.ID = "D1P01R1" }, func(d *DesignTarget) { d.ID = "D2P1R1" }, func(d *DesignTarget) { d.Source = "other" }, func(d *DesignTarget) { d.Room = 0 }, func(d *DesignTarget) { d.Page = 501 },
	} {
		item := goal.Items[6]
		change(&item)
		if item.matchesSource(goal.Sources) {
			t.Errorf("invalid binding accepted: %s", item.ID)
		}
	}
}

func TestPlanSnapshotExposesRegisteredReview(t *testing.T) {
	service, record, goal, _ := pendingPlanSnapshot(t, 4, 23)
	p := queryDesignRun(t, service, record, goal).DesignProgress
	if p == nil || !p.CanReviewPlan || p.FullBatchToken == "" {
		t.Fatal("missing current plan eligibility or valid quote")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(mustJSON(t, p), &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["can_review_plan"]) != "true" || (string(fields["sample_pending"]) == "true") != p.SamplePending {
		t.Fatal("registered plan-review page did not receive the current offer")
	}
}

func TestPlanSnapshotKeepsUnregisteredReviewInternal(t *testing.T) {
	service, record, goal, _ := pendingPlanSnapshot(t, 4, 23)
	service.PlanReviewEnabled = false
	p := queryDesignRun(t, service, record, goal).DesignProgress
	if p == nil || p.FullBatchToken == "" || !goal.canReviewPlan() {
		t.Fatal("missing current plan eligibility or valid quote")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(mustJSON(t, p), &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"can_review_plan", "sample_pending"} {
		if _, found := fields[key]; found {
			t.Fatalf("review capability exposed without a registered page: %s", key)
		}
	}
}
