package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"service/model"
)

func designQueryFixture(t *testing.T) (*QueryService, *model.AgentRunSnapshotRecord, designGoal, *querySignerFixture) {
	t.Helper()
	service, repo, _, signer := queryFixture()
	record := repo.snapshot
	intent := model.AgentIntentRecord{Version: 1, Decision: "execute", Plan: model.AgentIntentPlan{
		Domain: "architecture", Action: "generate", Workflow: "design_document", Scope: "all", ExpectedOutput: "pdf",
	}}
	raw, err := json.Marshal(intent)
	if err != nil || model.ValidateAgentIntentRecord(intent) != nil {
		t.Fatal("test intent invalid")
	}
	record.Run.DesignBriefJSON = string(raw)
	old := record.Artifacts[0]
	old.Record.Artifact.ArtifactNo = "art_" + strings.Repeat("5", 32)
	old.Record.Artifact.RunID = 60
	old.TaskNo = "run_" + strings.Repeat("6", 32)
	record.DesignArtifacts = []model.AgentQueryArtifact{old}
	source := record.Attachments[0].AttachmentNo
	room := DesignTarget{ID: "D1P1R1", Source: source, Page: 1, Kind: "room_render", Label: "一层·接待区", Room: 1, ArtifactID: record.Artifacts[0].Record.Artifact.ArtifactNo, RunID: 71, RoomBox: &analyzePlanBox{X: 10, Y: 25, Width: 30, Height: 20}}
	goal := designGoal{Version: 60, LastRun: 71, Intent: intent.Plan, Sources: []string{source}, BatchRun: 71, BatchTargets: []string{"D1P1R2"}, Quote: designQuote{Code: "private-quote", ApprovedRun: 71}, Items: []DesignTarget{
		{ID: "D1P1", Source: source, Page: 1, Kind: "color_plan", Label: "一层彩平", ArtifactID: old.Record.Artifact.ArtifactNo, RunID: 60},
		room, {ID: "D1P1R2", Source: source, Page: 1, Kind: "room_render", Label: "一层·餐厅", Room: 2, RunID: 71, ExecutionID: "private-execution"},
	}}
	return service, record, goal, signer
}

func queryDesignRun(t *testing.T, service *QueryService, record *model.AgentRunSnapshotRecord, goal designGoal) RunSnapshotView {
	t.Helper()
	raw, err := json.Marshal(goal)
	if err != nil {
		t.Fatal(err)
	}
	record.DesignGoal = raw
	view, err := service.RunSnapshot(context.Background(), record.Run.UserID, record.Run.TaskNo)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func TestAgentQueryDesignProgressAccountsForEarlierBatchesAndLocator(t *testing.T) {
	service, record, goal, signer := designQueryFixture(t)
	record.Run.Status = model.AgentRunStatusWaitingChildTask
	view := queryDesignRun(t, service, record, goal)
	p := view.DesignProgress
	if p == nil || p.Total != 3 || p.Completed != 2 || len(p.Items) != 3 || p.Items[2].Status != "running" {
		t.Fatalf("lost batch: %+v", p)
	}
	floor, room := p.Items[0], p.Items[1]
	if floor.Artifact == nil || floor.Artifact.TaskNo != record.DesignArtifacts[0].TaskNo || floor.Artifact.PreviewURL == "" ||
		room.Artifact == nil || room.Artifact.PreviewURL != view.Artifacts[0].PreviewURL || len(signer.keys) != 2 {
		t.Fatal("previews lost or signed repeatedly")
	}
	if room.PlanID != floor.ID || room.Room != "接待区" || room.Floor != "一层" || room.Box == nil || *room.Box != (analyzePlanBox{X: .1, Y: .25, Width: .3, Height: .2}) {
		t.Fatalf("wrong room locator: %+v", room)
	}
	raw, _ := json.Marshal(view)
	for _, forbidden := range []string{"private-quote", "private-execution", "object_key", "page_assets", "INTERNAL_MANIFEST_SECRET", "input_hash", "claim_unit", "run_id"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("raw design field escaped: %s", forbidden)
		}
	}
}

func TestAgentQueryDesignProgressDoesNotLeakOrInventCompletions(t *testing.T) {
	for _, mode := range []string{"daily", "stale", "invalid-page", "foreign", "missing", "broken-box", "quote", "terminal", "preview-expired", "duplicate", "selecting", "unrelated-workflow"} {
		t.Run(mode, func(t *testing.T) {
			service, record, goal, signer := designQueryFixture(t)
			record.Run.Status = model.AgentRunStatusExecutingTool
			switch mode {
			case "daily":
				_, record.Run.DesignBriefJSON = queryIntentFixture(t)
			case "stale":
				goal.LastRun--
			case "selecting":
				goal.SelectionPending = true
			case "unrelated-workflow":
				goal.Intent.Workflow = "room_render"
			case "invalid-page":
				goal.Items[1].Page = 2
			case "foreign":
				record.DesignArtifacts[0].Record.Artifact.UserID++
			case "missing":
				record.DesignArtifacts = nil
			case "broken-box":
				goal.Items[1].RoomBox.Width = 101
			case "quote":
				goal.Quote.ApprovedRun = 0
			case "terminal":
				record.Run.Status = model.AgentRunStatusFailed
			case "preview-expired":
				signer.fail = true
			case "duplicate":
				goal.Items[1].ArtifactID = goal.Items[0].ArtifactID
			}
			p := queryDesignRun(t, service, record, goal).DesignProgress
			switch mode {
			case "daily", "stale", "invalid-page", "duplicate", "selecting", "unrelated-workflow":
				if p != nil {
					t.Fatalf("unexpected design: %+v", p)
				}
			case "foreign", "missing":
				if p == nil || p.Completed != 1 || p.Items[0].Status != "unavailable" || p.Items[0].Artifact != nil || len(signer.keys) != 1 {
					t.Fatalf("invalid artifact counted: %+v", p)
				}
			case "broken-box":
				if p == nil || p.Items[1].Box != nil {
					t.Fatal("bad bounding box")
				}
			case "terminal":
				if p == nil || p.Items[2].Status != "unknown" {
					t.Fatal("an unresolved child must not be retried")
				}
			case "quote":
				if p == nil || p.Items[2].Status != "pending" {
					t.Fatal("idle run marked drawing")
				}
			case "preview-expired":
				if p == nil || p.Completed != 2 || !p.Items[0].Artifact.PreviewUnavailable {
					t.Fatal("unavailable signed URL lost a settled image")
				}
			}
		})
	}
}
