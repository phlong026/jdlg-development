package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"service/component"
	"service/model"
)

// Only the child result and responses are recorded fixtures. The processor,
// per-view approval, tool admission, charge, recovery and inspection are live
// in the same disposable database and conversation as the initial quote.
type replayRoomDispatch struct {
	store   *model.AIDrawStore
	worker  *RunProcessor
	service *RunService
	images  *processorTestTool
	reader  *proposalImageReaderFake
	rooms   *roomReplay
	read    func(string) []byte
	load    func() *model.AgentTaskState
	once    func(string, string) *model.AgentRunRecord
}

func (d replayRoomDispatch) run(t *testing.T, owner int64, conversation, out string, fixture fullBatchReplay, quote designGoal) {
	t.Helper()
	ctx := t.Context()
	digests := map[string]string{}
	for _, r := range fixture.Targets {
		digests[r.ID] = r.SHA256
	}
	g := quote
	var receipt []map[string]any
	for i, item := range quote.Items {
		if item.Kind != "room_render" || item.Question != "" {
			continue
		}
		id := item.roomID()
		data := d.read(id + ".png")
		if hashOf(data) != digests[id] || len(d.rooms.data[id].Observation) == 0 {
			t.Fatalf("missing historical result or observation for %s", id)
		}
		input := CreateRunInput{ClientRequestID: "frame_" + item.ID, ConversationID: conversation,
			ModelCode: "design_pro", Prompt: mobileBatchPrefix + g.batchToken() + " " + item.ID}
		first, err := d.service.Create(ctx, owner, input)
		if err != nil || first.Reused {
			t.Fatal("fresh frame approval", item.ID, err)
		}
		if duplicate, err := d.service.Create(ctx, owner, input); err != nil || !duplicate.Reused || duplicate.TaskNo != first.TaskNo {
			t.Fatal("client retry was not idempotent", item.ID, err)
		}
		calls := 0
		d.worker.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
			return runMySQLResponder(func(_ context.Context, req ResponsesRequest, _ func(string) error) (*ResponsesResult, error) {
				calls++
				if calls == 1 && !req.IntentFormat && req.SchemaName == "" {
					var args map[string]any
					if err := json.Unmarshal([]byte(imageToolTestArgs), &args); err != nil {
						t.Fatal(err)
					}
					args["step_name"], args["purpose"] = item.ID, item.Kind
					args["generation_mode"], args["internal_references"] = "image_to_image", []model.AgentInternalObject{g.PageAssets[item.pageKey()]}
					return processorTestCallResult(calls, "generate_image", string(mustJSON(t, args))), nil
				}
				if calls != 2 || req.SchemaName != "spatial_check" || !strings.Contains(req.Instructions, "逐点观察") {
					t.Fatal("unexpected request or missing structural review", item.ID, calls, req.SchemaName)
				}
				// Return the exact historical response. Never transplant a current
				// frame token, view ID or approval into the old observation.
				return processorTestResult(calls, string(d.rooms.data[id].Observation)), nil
			}), nil
		}
		childNo := d.prepareChild(t, item, g.PageAssets[item.pageKey()], data)
		pending := d.once(first.TaskNo, model.AgentRunStatusWaitingChildTask)
		checkpoint := d.load()
		claimed, err := loadDesignGoal(checkpoint)
		if err != nil || calls != 1 || *childNo == "" || !slices.Equal(claimed.BatchTargets, []string{item.ID}) || claimed.Attempts != 1 || len(claimed.Items) != len(quote.Items) ||
			claimed.Items[i].ExecutionID == "" || savedRoomBrief(checkpoint, claimed.Items[i], g.PageAssets[item.pageKey()]) == nil {
			t.Fatal("invalid frame claim or missing checkpoint", item.ID, err)
		}
		d.settleChild(t, pending.Run, item, *childNo, g.PageAssets[item.pageKey()], data)
		d.once(first.TaskNo, model.AgentRunStatusCompleted)
		g, err = loadDesignGoal(d.load())
		if err != nil || len(g.Items) != len(quote.Items) || g.Document != "" || calls != 2 || g.acceptsBatch(input.Prompt, g.LastRun) {
			t.Fatal("unexpected approval, publication or request after recovery", item.ID, err)
		}
		got := g.Items[i]
		inspection := got.currentInspection()
		if got.ID != item.ID || got.ExecutionID != claimed.Items[i].ExecutionID || got.ArtifactID == "" || inspection == nil || inspection.Verdict != SpatialReviewNeeded ||
			inspection.ImageSHA256 != digests[id] || !inspection.boundToRoom(got) ||
			!roomAcceptances(g.Items)[id].blocked() {
			t.Fatal("old drawing signed for a new camera or no inspection", item.ID)
		}
		var jobs, balance, docs int
		err = d.store.DB.QueryRowContext(ctx, "SELECT stones,(SELECT COUNT(*) FROM ai_tasks WHERE user_id=?),(SELECT COUNT(*) FROM agent_documents WHERE user_id=?) FROM users WHERE id=?", owner, owner, owner).Scan(&balance, &jobs, &docs)
		if err != nil || jobs != len(receipt)+1 || balance != 1000-20*jobs || docs != 0 {
			t.Fatalf("frame %s jobs=%d balance=%d docs=%d: %v", item.ID, jobs, balance, docs, err)
		}
		receipt = append(receipt, map[string]any{"target": item.ID, "page_sha256": g.PageAssets[item.pageKey()].SHA256,
			"archived_sha256": digests[id], "jobs": jobs, "balance": balance, "result": inspection.Verdict})
		t.Logf("%s resumed, one simulated child, duplicate approval reused, historical observation rejected", item.ID)
	}
	if claimed, err := d.worker.RunOnce(ctx); claimed || err != nil {
		t.Fatal("extra continuation", err)
	}
	if len(receipt) == 0 {
		t.Fatal("no dispatchable frames exercised")
	}
	if err := os.WriteFile(filepath.Join(out, "room-replay.json"), mustJSON(t, receipt), 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("verified %d distinct frame approvals, child recoveries and blocked historical observations", len(receipt))
}

func (d replayRoomDispatch) prepareChild(t *testing.T, item DesignTarget, page model.AgentInternalObject, data []byte) *string {
	t.Helper()
	runtime := NewImageToolRuntime(component.NewAIDrawService(d.store), model.NewAgentArtifactModel(d.store.DB))
	var child string
	d.images.advance = func(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
		target := in.DesignTarget
		if target == nil || target.ID != item.ID || target.Reference != page || target.UnitStones != 20 || in.ChildTaskNo != child {
			t.Fatal("wrong frame, price or child recovery", item.ID)
		}
		result, err := runtime.Advance(ctx, in)
		if err != nil {
			t.Fatal("child advance", err)
		}
		if child == "" {
			if result.Status != "pending" || result.ChildTaskNo == "" {
				t.Fatal("missing pending child", item.ID, result.ErrorCode)
			}
			child = result.ChildTaskNo
			if retry, err := runtime.Advance(ctx, in); err != nil || retry.ChildTaskNo != child || retry.Status != "pending" {
				t.Fatal("child submission was not idempotent", item.ID, err)
			}
		} else {
			var completed struct{ Images []model.AgentArtifactSummary }
			if result.Status != "completed" || result.ChildTaskNo != child || json.Unmarshal(result.Output, &completed) != nil || len(completed.Images) != 1 {
				t.Fatal("missing registered fixture image", item.ID)
			}
			d.reader.data[completed.Images[0].ArtifactID] = data
		}
		return result, nil
	}
	return &child
}

// No live provider. Validate the persisted control and page before satisfying
// the waiting child with test-only metadata for an existing historical image.
func (d replayRoomDispatch) settleChild(t *testing.T, run model.AgentRun, item DesignTarget, task string, page model.AgentInternalObject, data []byte) {
	t.Helper()
	ctx := t.Context()
	child, err := d.store.BeginDispatch(ctx, task)
	if err != nil || child.UserID != run.UserID || child.ConversationID != run.ConversationID || child.ChargedStones != 20 || child.RequestedCount != 1 {
		t.Fatal("invalid child ownership or charge", item.ID, err)
	}
	var frozen struct {
		Prompt  string
		Control model.AgentPlanControl `json:"agent_plan_control"`
	}
	plan, err := model.NewAgentDrawReferenceModel(d.store.DB).OwnedPlan(ctx, run.UserID, task)
	if err != nil || plan.RunID != run.ID || plan.SourceArtifactID != "" || !slices.Equal(plan.InternalReferences, []model.AgentInternalObject{page}) ||
		json.Unmarshal([]byte(child.RequestPayload), &frozen) != nil || !reflect.DeepEqual(frozen.Control, item.Structure.Reference) || !strings.Contains(frozen.Prompt, planMarkerGuide) {
		t.Fatal("lost original page or camera control at dispatch", item.ID, err)
	}
	folder := fmt.Sprintf("ai_assets/agent/results/%d/%s/%s/", run.UserID, task, child.ExecutionID[5:37])
	raw := model.AgentStoredObject{ObjectKey: folder + "raw.png", MIMEType: "image/png", Size: int64(len(data)), SHA256: hashOf(data)}
	preview := raw
	preview.ObjectKey = folder + "preview.png"
	manifest := model.AgentImageManifest{Version: 1, Images: []model.AgentStoredImage{{Raw: raw, Preview: &preview}}}
	_, err = d.store.Settle(ctx, model.AIDrawSettlement{TaskNo: task, Status: "success", GeneratedCount: 1, ResultPayload: mustJSON(t, map[string]any{"agent_storage": manifest})})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.store.DB.ExecContext(ctx, "UPDATE agent_runs SET next_retry_at=NULL WHERE id=?", run.ID); err != nil {
		t.Fatal(err)
	}
}
