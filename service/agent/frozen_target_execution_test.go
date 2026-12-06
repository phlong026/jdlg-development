package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"

	"service/model"
)

func frozenTargetTestRecord(plan model.AgentIntentPlan) *model.AgentIntentRecord {
	if plan.Action == "" {
		plan.Action = "generate"
	}
	if plan.ExpectedOutput == "" {
		plan.ExpectedOutput = "image"
	}
	if plan.Workflow == "" {
		plan.Workflow = "image"
	}
	if plan.Scope == "" {
		plan.Scope = "single"
	}
	if plan.AttachmentIDs == nil {
		plan.AttachmentIDs = []string{}
	}
	if plan.Constraints == nil {
		plan.Constraints = []string{}
	}
	if plan.MissingInputs == nil {
		plan.MissingInputs = []string{}
	}
	return &model.AgentIntentRecord{Version: 1, Plan: plan, Decision: "execute"}
}

func frozenTargetTestInvocation(raw string, refs []string, source string) ToolInvocation {
	in := imageToolTestInvocation()
	in.Call.Arguments = json.RawMessage(raw)
	in.AttachmentIDs = refs
	in.SourceArtifactID = source
	return in
}

func frozenTargetTestArgs(t *testing.T, refs []string, source any, count int64, preserve bool) string {
	t.Helper()
	if refs == nil {
		refs = []string{}
	}
	encoded, err := json.Marshal(refs)
	if err != nil {
		t.Fatal(err)
	}
	sourceJSON, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	arguments := imageToolTestArgs
	if len(refs) > 0 || source != nil {
		arguments = strings.Replace(arguments, `"text_to_image"`, `"image_to_image"`, 1)
	}
	parts := strings.Split(arguments, `"preserve_structure":true`)
	if len(parts) != 2 {
		t.Fatal("fixture shape changed")
	}
	raw := parts[0] + `"preserve_structure":` + strconv.FormatBool(preserve) + parts[1]
	raw = strings.Replace(raw, `"reference_attachment_ids":[]`, `"reference_attachment_ids":`+string(encoded), 1)
	raw = strings.Replace(raw, `"source_artifact_id":null`, `"source_artifact_id":`+string(sourceJSON), 1)
	raw = strings.Replace(raw, `"generate_count":1`, `"generate_count":`+strconv.FormatInt(count, 10), 1)
	return raw
}

func mustMarshalJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestAgentFrozenTargetBindsActualToolArgumentsBeforeBilling(t *testing.T) {
	first := "att_11111111111111111111111111111111"
	second := "att_22222222222222222222222222222222"
	tests := []struct {
		name     string
		plan     model.AgentIntentPlan
		refs     []string
		source   any
		count    int64
		preserve bool
	}{
		{
			name:     "frozen count cannot grow",
			plan:     model.AgentIntentPlan{Action: "generate", Workflow: "image", Scope: "single", ExpectedOutput: "image", ExpectedCount: int64Ptr(1), AttachmentIDs: []string{}, Constraints: []string{}, MissingInputs: []string{}},
			refs:     []string{},
			source:   nil,
			count:    2,
			preserve: true,
		},
		{
			name:     "reference must be in frozen subset",
			plan:     model.AgentIntentPlan{Action: "generate", Workflow: "image", Scope: "single", ExpectedOutput: "image", ExpectedCount: int64Ptr(1), AttachmentIDs: []string{first}, Constraints: []string{}, MissingInputs: []string{}},
			refs:     []string{second},
			source:   nil,
			count:    1,
			preserve: true,
		},
		{
			name:     "request attachment outside frozen subset",
			plan:     model.AgentIntentPlan{Action: "generate", Workflow: "image", Scope: "single", ExpectedOutput: "image", ExpectedCount: int64Ptr(1), AttachmentIDs: []string{first}, Constraints: []string{}, MissingInputs: []string{}},
			refs:     []string{first, second},
			source:   nil,
			count:    1,
			preserve: true,
		},
		{
			name:     "preserve structure follows frozen plan",
			plan:     model.AgentIntentPlan{Action: "generate", Workflow: "image", Scope: "single", ExpectedOutput: "image", ExpectedCount: int64Ptr(1), AttachmentIDs: []string{}, Constraints: []string{}, MissingInputs: []string{}, PreserveStructure: true},
			refs:     []string{},
			source:   nil,
			count:    1,
			preserve: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			requestRefs := append([]string(nil), tc.plan.AttachmentIDs...)
			requestRefs = append(requestRefs, tc.refs...)
			seen := map[string]bool{}
			unique := requestRefs[:0]
			for _, id := range requestRefs {
				if !seen[id] {
					seen[id] = true
					unique = append(unique, id)
				}
			}
			in := frozenTargetTestInvocation(frozenTargetTestArgs(t, tc.refs, tc.source, tc.count, tc.preserve), unique, tc.plan.SourceArtifactID)
			in.FrozenExecution = true
			in.FrozenTarget = frozenTargetTestRecord(tc.plan)
			record := frozenTargetTestRecord(tc.plan)
			if err := model.ValidateAgentIntentRecord(*record); err != nil {
				t.Fatalf("invalid fixture plan: %v", err)
			}
			draw := &imageToolDrawFake{}
			out, err := NewImageToolRuntime(draw, &imageToolArtifactFake{}).Advance(context.Background(), in)
			if err == nil && out.Status != "failed" {
				t.Fatalf("frozen target violation reached billing/task creation: %+v", out)
			}
			if draw.createCalls != 0 || draw.newTasks != 0 {
				t.Fatalf("rejected call had side effects: create=%d new=%d", draw.createCalls, draw.newTasks)
			}
		})
	}
}

func TestAgentFrozenTargetRejectsCommittedCountOverflow(t *testing.T) {
	source := "art_11111111111111111111111111111111"
	plan := model.AgentIntentPlan{Action: "revise", Workflow: "image", Scope: "single", ExpectedOutput: "image", ExpectedCount: int64Ptr(1), AttachmentIDs: []string{}, SourceArtifactID: source, PreserveStructure: true, Constraints: []string{}, MissingInputs: []string{}}
	frozen := frozenTargetTestRecord(plan)
	in := frozenTargetTestInvocation(frozenTargetTestArgs(t, nil, source, 1, true), nil, source)
	in.FrozenExecution = true
	in.FrozenTarget = frozen
	draw := &imageToolDrawFake{}
	out, err := NewImageToolRuntime(draw, &imageToolArtifactFake{}).Advance(context.Background(), in)
	if err != nil || out.ChildTaskNo == "" {
		t.Fatalf("initial call failed: %+v %v", out, err)
	}
	draw.child.Status = "completed"
	second := imageToolTestInvocation()
	second.FrozenExecution = true
	second.Call.Arguments = json.RawMessage(frozenTargetTestArgs(t, nil, source, 1, true))
	second.SourceArtifactID = source
	second.FrozenTarget = frozen
	second.Claim.Run.DesignBriefJSON = string(mustMarshalJSON(t, frozen))
	second.Call.CallID = "provider_call_2"
	second.ExecutionID = runToolExecutionID(second.Claim.Run.ID, second.Call.CallID)
	before := draw.createCalls
	secondOut, secondErr := NewImageToolRuntime(draw, &imageToolArtifactFake{}).Advance(context.Background(), second)
	if secondErr == nil && secondOut.Status != "failed" {
		t.Fatalf("committed count did not constrain second call: %+v", secondOut)
	}
	if draw.createCalls != before {
		t.Fatal("overflow request reached billing")
	}
}

func TestAgentFrozenTargetProcessorRejectsCumulativeToolCalls(t *testing.T) {
	tests := []struct {
		name      string
		wantCalls int
		wantErr   string
	}{
		{name: "legal_split", wantCalls: 0},
		{name: "overspend", wantCalls: 2, wantErr: "protocol_error"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			advanced := 0
			runtime := &frozenProcessorTool{advance: func(_ context.Context, in ToolInvocation) (ToolOutcome, error) {
				advanced++
				return ToolOutcome{Status: "completed", ChildTaskNo: model.AgentDrawTaskNo(in.ExecutionID), Output: json.RawMessage(`{"status":"completed"}`)}, nil
			}}
			f := newProcessorTestFixture(t, runtime)
			f.editState(t, func(record *model.AgentRunRecord, state *RunExecutionContext) {
				state.Version = 2
				state.RequestPurpose = runPurposeExecution
				state.Phase = RunPhaseModelReady
				state.Attachments = nil
				state.SourceArtifactID = ""
				state.Tools = []RunToolDefinition{{Name: "generate_image", Description: "生成效果图", Parameters: append(json.RawMessage(nil), runtime.Definitions()[0].Parameters...)}}
				frozen := frozenTargetTestRecord(model.AgentIntentPlan{Action: "generate", Workflow: "image", Scope: "single",
					ExpectedOutput: "image", ExpectedCount: int64Ptr(1), AttachmentIDs: []string{}, Constraints: []string{}, MissingInputs: []string{}})
				state.Intent = frozen
				brief, err := json.Marshal(frozen)
				if err != nil {
					t.Fatal(err)
				}
				state.History = []RunHistoryMessage{{Role: "user", Text: "根据冻结目标生成一张效果图"}}
				record.Request.AttachmentIDs = nil
				record.Request.SourceArtifactID = ""
				record.Run.DesignBriefJSON = string(brief)
			})
			f.responder.fn = func(_ context.Context, _ ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
				result := processorTestResult(n, "")
				result.OutputItems = nil
				if test.wantCalls == 0 && n == 1 {
					args := frozenTargetTestArgs(t, nil, nil, 1, false)
					raw, _ := json.Marshal(map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "generate_image", "arguments": args, "status": "completed"})
					result.OutputItems = []json.RawMessage{raw}
					result.ToolCalls = []ToolCall{{CallID: "call_1", OutputItemID: "fc_1", Name: "generate_image", Arguments: json.RawMessage(args)}}
					return result, nil
				}
				for index := 0; index < test.wantCalls; index++ {
					callID, itemID := fmt.Sprintf("call_%d", index+2), fmt.Sprintf("fc_%d", index+2)
					args := frozenTargetTestArgs(t, nil, nil, 1, false)
					raw, _ := json.Marshal(map[string]any{"type": "function_call", "id": itemID, "call_id": callID, "name": "generate_image", "arguments": args, "status": "completed"})
					result.OutputItems = append(result.OutputItems, raw)
					result.ToolCalls = append(result.ToolCalls, ToolCall{CallID: callID, OutputItemID: itemID, Name: "generate_image", Arguments: json.RawMessage(args)})
				}
				return result, nil
			}
			f.run(t)
			record, _, _ := f.repo.snapshot()
			if test.wantErr != "" && (record.Run.Status != model.AgentRunStatusFailed || record.Run.ErrorCode != test.wantErr) {
				t.Fatalf("cumulative frozen bound not enforced: status=%s code=%s", record.Run.Status, record.Run.ErrorCode)
			}
			if test.wantCalls > 0 {
				if advanced != 0 {
					t.Fatalf("rejected tool calls reached runtime: %d", advanced)
				}
			}
			var persisted model.AgentIntentRecord
			if err := json.Unmarshal([]byte(record.Run.DesignBriefJSON), &persisted); err != nil || persisted.Plan.ExpectedCount == nil || *persisted.Plan.ExpectedCount != 1 {
				t.Fatal("persisted frozen target was modified by rejected calls")
			}
		})
	}
}

func TestAgentFrozenTargetRecoveryReusesCommittedResultWithoutNewBilling(t *testing.T) {
	plan := model.AgentIntentPlan{Action: "generate", Workflow: "image", Scope: "single", ExpectedOutput: "image", ExpectedCount: int64Ptr(1), AttachmentIDs: []string{}, Constraints: []string{}, MissingInputs: []string{}}
	source := "art_11111111111111111111111111111111"
	plan.Action = "revise"
	plan.SourceArtifactID = source
	plan.PreserveStructure = true
	in := frozenTargetTestInvocation(frozenTargetTestArgs(t, []string{}, source, 1, true), nil, source)
	in.FrozenExecution = true
	in.Claim.Run.ID = 12
	in.FrozenTarget = frozenTargetTestRecord(plan)
	in.ExecutionID = runToolExecutionID(in.Claim.Run.ID, in.Call.CallID)
	draw := &imageToolDrawFake{}
	runtime := NewImageToolRuntime(draw, &imageToolArtifactFake{})
	first, err := runtime.Advance(context.Background(), in)
	if err != nil || first.Status != "pending" {
		t.Fatalf("initial call failed: %+v %v", first, err)
	}
	draw.child.Status = "success"
	in.ChildTaskNo = first.ChildTaskNo
	replay, err := runtime.Advance(context.Background(), in)
	if err != nil || replay.Status != "completed" || draw.newTasks != 1 || draw.createCalls != 2 {
		t.Fatalf("replay did not reuse committed child: %+v %v", replay, err)
	}
	in.FrozenTarget = nil
	if _, err := runtime.Advance(context.Background(), in); err == nil {
		t.Fatal("recovery without persisted frozen target accepted")
	}
	tampered := frozenTargetTestRecord(plan)
	tampered.Plan.ExpectedCount = int64Ptr(2)
	if _, err := runtime.Advance(context.Background(), in); err == nil {
		t.Fatal("recovery without a frozen target accepted")
	}
	raw, err := json.Marshal(tampered)
	if err != nil {
		t.Fatal(err)
	}
	in.Claim.Run.DesignBriefJSON = string(raw)
	if _, err := runtime.Advance(context.Background(), in); err == nil {
		t.Fatal("recovery with altered frozen target accepted")
	}
}

func TestAgentFrozenTargetExecutionInstructions(t *testing.T) {
	state := &RunExecutionContext{Version: 2, RequestPurpose: runPurposeExecution,
		Intent: frozenTargetTestRecord(model.AgentIntentPlan{Action: "generate", Workflow: "image", Scope: "single", ExpectedOutput: "image", ExpectedCount: int64Ptr(1), AttachmentIDs: []string{}, Constraints: []string{}, MissingInputs: []string{}})}
	x := &runProcessorExecution{state: state}
	req := x.request()
	if !strings.Contains(req.Instructions, "冻结目标") || !strings.Contains(req.Instructions, "不得增加生成数量") {
		t.Fatalf("execution instructions omit frozen target limits: %q", req.Instructions)
	}
}

func TestAgentFrozenTargetConcurrentReplaysShareOneCommittedChild(t *testing.T) {
	plan := model.AgentIntentPlan{Action: "generate", Workflow: "image", Scope: "single", ExpectedOutput: "image",
		ExpectedCount: int64Ptr(1), AttachmentIDs: []string{}, PreserveStructure: true, Constraints: []string{}, MissingInputs: []string{}}
	draw := &imageToolDrawFake{mu: &sync.Mutex{}}
	artifacts := &imageToolArtifactFake{}
	runtime := NewImageToolRuntime(draw, artifacts)
	start := make(chan struct{})
	var wait sync.WaitGroup
	results := make([]ToolOutcome, 6)
	errs := make([]error, 6)
	for index := range results {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			in := frozenTargetTestInvocation(frozenTargetTestArgs(t, nil, nil, 1, true), nil, "")
			in.FrozenExecution = true
			in.FrozenTarget = frozenTargetTestRecord(plan)
			<-start
			results[index], errs[index] = runtime.Advance(context.Background(), in)
		}(index)
	}
	close(start)
	wait.Wait()
	for index := range results {
		if errs[index] != nil || results[index].Status != "pending" {
			t.Fatalf("replay %d: %+v %v", index, results[index], errs[index])
		}
	}
	if draw.newTasks != 1 {
		t.Fatalf("concurrent replays created %d children", draw.newTasks)
	}
}

func TestAgentRunProcessorRejectsFrozenTargetViolationBeforeBilling(t *testing.T) {
	advanced := 0
	runtime := &frozenProcessorTool{advance: func(context.Context, ToolInvocation) (ToolOutcome, error) {
		advanced++
		return ToolOutcome{}, errors.New("tool must not start")
	}}
	f := newProcessorTestFixture(t, runtime)
	f.editState(t, func(record *model.AgentRunRecord, state *RunExecutionContext) {
		state.Version = 2
		state.RequestPurpose = runPurposeExecution
		state.Phase = RunPhaseModelReady
		state.Attachments = nil
		state.SourceArtifactID = ""
		state.Tools = []RunToolDefinition{{Name: "generate_image", Description: "生成效果图", Parameters: append(json.RawMessage(nil), runtime.Definitions()[0].Parameters...)}}
		state.Intent = frozenTargetTestRecord(model.AgentIntentPlan{Action: "generate", Workflow: "image", Scope: "single",
			ExpectedOutput: "image", ExpectedCount: int64Ptr(1), AttachmentIDs: []string{}, Constraints: []string{}, MissingInputs: []string{}})
		record.Request.AttachmentIDs = nil
		record.Request.SourceArtifactID = ""
		record.Run.DesignBriefJSON = ""
	})
	args := frozenTargetTestArgs(t, nil, nil, 2, true)
	f.responder.fn = func(_ context.Context, _ ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		result := processorTestResult(n, "")
		callID, itemID := "call_frozen", "fc_frozen"
		raw, _ := json.Marshal(map[string]any{"type": "function_call", "id": itemID, "call_id": callID, "name": "generate_image", "arguments": args, "status": "completed"})
		result.OutputItems = []json.RawMessage{raw}
		result.ToolCalls = []ToolCall{{CallID: callID, OutputItemID: itemID, Name: "generate_image", Arguments: json.RawMessage(args)}}
		return result, nil
	}
	f.run(t)
	record, _, _ := f.repo.snapshot()
	usageCalls, _ := f.usage.snapshot()
	if record.Run.Status != model.AgentRunStatusFailed || record.Run.ErrorCode != "protocol_error" {
		t.Fatalf("frozen violation did not fail before tool: status=%s code=%s", record.Run.Status, record.Run.ErrorCode)
	}
	if advanced != 0 || usageCalls != 1 {
		t.Fatalf("unexpected side effects: tool=%d usage=%d", advanced, usageCalls)
	}
}

type frozenProcessorTool struct {
	advance func(context.Context, ToolInvocation) (ToolOutcome, error)
}

func (r *frozenProcessorTool) Definitions() []ToolDefinition {
	return []ToolDefinition{{Name: "generate_image", Description: "生成效果图", Parameters: json.RawMessage(imageToolParameters)}}
}

func (r *frozenProcessorTool) Advance(ctx context.Context, value ToolInvocation) (ToolOutcome, error) {
	return r.advance(ctx, value)
}

func int64Ptr(value int64) *int64 { return &value }
