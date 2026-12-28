package agent

import (
	"context"
	"encoding/json"
	"service/model"
	"strings"
	"testing"
)

func TestRoomProgressHidesRawPlanMemory(t *testing.T) {
	state := &model.AgentTaskState{Counters: json.RawMessage(`{"rounds":2,"room_briefs":{"items":{"D1P1R1":{"source_sha256":"PRIVATE_HASH"}}}}`)}
	got := string(taskProgressInput(state))
	if strings.Contains(got, "room_briefs") || strings.Contains(got, "PRIVATE_HASH") || !strings.Contains(got, "rounds") {
		t.Fatalf("progress leaked room context or lost counters: %s", got)
	}
}

func TestRoomReviewIsBoundToImageBeforeRepairOffer(t *testing.T) {
	f := newSpatialVisionFixture(t)
	g := f.goal
	room := &g.Items[len(g.Items)-1]
	v := SpatialReview{TargetID: room.ID, ArtifactID: room.ArtifactID, Verdict: SpatialRepair, Issue: "fixed_features", Evidence: "台盆数量不同", Correction: "在台面内恢复双台盆", Confidence: .96, Box: &analyzePlanBox{X: 5, Y: 35, Width: 33, Height: 27}}
	room.Inspection = &v
	g.collectRoomChecks()
	if g.Spatial == nil || g.Spatial.Status != "needs_review" || g.Spatial.Checked != 1 || g.Spatial.Limit != 0 || g.Spatial.pendingRepairs() != 1 || g.Spatial.Repaired != 0 {
		t.Fatalf("inspection bypassed explicit budget or not reusable: %+v", g.Spatial)
	}
	g.Spatial = nil
	room.ArtifactID = "art_" + repeatHex('e')
	g.collectRoomChecks()
	if g.Spatial != nil {
		t.Fatal("stale inspection activated")
	}
	if q, ok := designQueryItem(&g, *room); !ok || q.RoomCheck != "" {
		t.Fatal("stale inspection in public receipt")
	}
}

func TestRoomPipelineBindsPromptAndReusesWithoutAnotherCall(t *testing.T) {
	in, _, ref, fake := roomBriefFixture(t)
	in.DesignTarget.Reference = ref
	in.Call.Name = "generate_image"
	call := &RunToolCall{}
	if err := bindRoomGuidance(context.Background(), in, call); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(in.DesignTarget.roomGuidance, "水槽与灶台位于不同墙面") {
		t.Fatal(in.DesignTarget.roomGuidance)
	}
	in.DesignTarget.roomGuidance = ""
	call.RoomPhase = "brief"
	if err := bindRoomGuidance(context.Background(), in, call); err != nil || len(fake.calls) != 1 || in.DesignTarget.roomGuidance == "" {
		t.Fatal("lost frozen brief", err)
	}
	in.Tasks.(*taskStateFake).state.Counters = nil
	if err := bindRoomGuidance(context.Background(), in, call); err == nil || len(fake.calls) != 1 {
		t.Fatal("unconfirmed model result was retried")
	}
}

func TestRoomJournalRestoresOnlyAnIdenticalModelInput(t *testing.T) {
	call := ModelJSONCall{SchemaName: "room_brief", UserContent: []json.RawMessage{json.RawMessage(`{"type":"input_text","text":"source-1"}`)}}
	tool := RunToolCall{Name: "generate_image", Started: true, RoomPhase: "brief"}
	tool.cacheRoomReply(call, roomBriefAnswer)
	if !tool.validRoomCheckpoint(true) || tool.validRoomCheckpoint(false) {
		t.Fatal("room checkpoint not bound to frozen feature")
	}
	x := &runProcessorExecution{lease: &runProcessorLease{}, state: &RunExecutionContext{RoomChecks: true, Pending: &RunResponseCheckpoint{ToolCalls: []RunToolCall{tool}}}}
	got, err := (&runModelCaller{x: x}).JSON(context.Background(), call)
	if err != nil || string(got) != roomBriefAnswer || x.state.RequestSeq != 0 {
		t.Fatalf("could not recover before another billable call: %v", err)
	}
	call.UserContent[0] = json.RawMessage(`{"type":"input_text","text":"source-2"}`)
	if _, err = (&runModelCaller{x: x}).JSON(context.Background(), call); err == nil {
		t.Fatal("reused another room's observation")
	}
	tool.Name = "build_document"
	if tool.validRoomCheckpoint(true) {
		t.Fatal("unrelated tool accepted checkpoint")
	}
	tool.Name, tool.RoomPhase = "generate_image", "arbitrary"
	if tool.validRoomCheckpoint(true) {
		t.Fatal("arbitrary phase accepted")
	}
}

func TestRoomRejectsAmbiguousOutcomeButAllowsKnownBackoff(t *testing.T) {
	if roomModelFailure(&ResponsesError{Retryable: true, Code: "rate_limited", HTTPStatus: 429}) != "" {
		t.Fatal("known rejection did not back off")
	}
	if roomModelFailure(&ResponsesError{Retryable: true, OutcomeUnknown: true, Code: "timeout"}) != "provider_outcome_unknown" {
		t.Fatal("ambiguous rejection could bill twice")
	}
}

func TestRoomEditionCarriesReviewWarningAndPlanGuidance(t *testing.T) {
	in, room, ref, _ := roomBriefFixture(t)
	in.DesignTarget.Reference = ref
	if _, err := ensureRoomBrief(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	s := in.Tasks.(*taskStateFake).state
	g, _ := loadDesignGoal(s)
	g.RoomChecks = true
	g.Intent.Workflow = "design_document"
	room.ArtifactID = "art_" + repeatHex('a')
	room.Inspection = &SpatialReview{TargetID: room.ID, ArtifactID: room.ArtifactID, Verdict: SpatialReviewNeeded, Conflicts: []string{"布局"}, Issue: "uncertain", Evidence: "转角布局需核对"}
	g.Items = []DesignTarget{room}
	g.collectRoomChecks()
	if note := g.editionReviewNote(false); !strings.Contains(note, "布局") {
		t.Fatal(note)
	}
	text := g.roomWritingGuide(s, room.ID+" "+room.Label)
	if !strings.Contains(text, "灶台") || !strings.Contains(text, "待核") || strings.Contains(text, "转角布局需核对") {
		t.Fatal("room description must use only validated context", text)
	}
	if g.roomWritingGuide(s, "D1P1R2 "+room.Label) != "" {
		t.Fatal("bound wrong room")
	}
}

func TestRoomCheckpointRestoresRateLimitBackoffAfterJournalCrash(t *testing.T) {
	c, record, state := runCipherFixture(t)
	state.Tools, state.Phase, state.RoomChecks = extendedFrozenTools(), RunPhaseToolPending, true
	state.ToolCount, state.RequestSeq = 1, 2
	x := &runProcessorExecution{state: state, lease: &runProcessorLease{claim: model.AgentRunClaim{AgentRunRecord: record}}}
	fact := x.usageRecordFor(&RunResponseCheckpoint{Status: "failed", Error: &ResponsesError{Code: "rate_limited", Retryable: true, HTTPStatus: 429}})
	prior := fact
	prior.RequestSeq, prior.RequestStatus, prior.ErrorCode = 1, "success", ""
	state.Pending = &RunResponseCheckpoint{Status: "completed", ToolCalls: []RunToolCall{{CallID: "call_1", Name: "generate_image", RoomPhase: "planned", Started: true}}, UsageRecord: prior}
	state.ToolModelCall = &RunToolModelCall{Purpose: "analyze_plan", Fact: fact, Done: true, RoomRetryable: true}
	sealed := runCipherSeal(t, c, record, state)
	durable, e := c.Open(sealed)
	if e != nil || !durable.roomBackoffPending() {
		t.Fatal("lost known rejection", e)
	}
	f := newProcessorTestFixture(t, nil)
	f.repo.record = sealed
	claim, err := f.repo.Claim(context.Background(), 0)
	if err != nil || claim == nil {
		t.Fatal("claim recovery checkpoint", err)
	}
	lease := newRunProcessorLease(context.Background(), f.p, *claim)
	defer lease.close()
	recovery := &runProcessorExecution{p: f.p, lease: lease, state: f.state(t)}
	if done, err := recovery.settleToolModelCall(); !done || err != nil {
		t.Fatal("known rejection must release the worker", err)
	}
	saved := f.state(t)
	row, _, _ := f.repo.snapshot()
	_, facts := f.usage.snapshot()
	if row.Run.Status != model.AgentRunStatusRetryWaiting || row.Run.ErrorCode != "tool_pending_retry" ||
		saved.ToolModelCall != nil || saved.ToolRetryCount != 1 || len(facts) != 1 || facts[2].ErrorCode != fact.ErrorCode ||
		f.responder.calls.Load() != 0 || saved.roomTool() == nil || saved.roomTool().RoomPhase != "planned" {
		t.Fatal("recovery must record usage, clear the journal and persist backoff without another request")
	}
	durable.ToolModelCall.Done = false
	if durable.roomBackoffPending() {
		t.Fatal("unknown outcome marked retryable")
	}
	durable.ToolModelCall.Done = true
	durable.ToolModelCall.RoomRetryable = false
	if durable.roomBackoffPending() {
		t.Fatal("non-retryable answer retried")
	}
}

func TestRoomCannotVerifyAnotherVersionWithoutItsSavedBrief(t *testing.T) {
	f := newSpatialVisionFixture(t)
	f.goal.RoomChecks = true
	v := f.check(t, SpatialReviewNeeded)
	if len(f.model.calls) != 0 || !strings.Contains(v.Evidence, "房间") {
		t.Fatal("lost room guidance still spent a model request or approved a room", v)
	}
}
