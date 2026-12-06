package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"service/component"
	"service/model"
)

const imageToolTestArgs = `{"design_brief":{"building_type":"villa","floors":2,"style":"现代中式","exterior_material":"石材","roof":"坡屋顶","preserve_structure":true},"reference_attachment_ids":[],"source_artifact_id":null,"generation_mode":"text_to_image","aspect_ratio":"16:9","generate_count":1,"user_instructions":"根据设计需求生成效果图"}`

func imageToolTestInvocation() ToolInvocation {
	in := ToolInvocation{Claim: model.AgentRunClaim{AgentRunRecord: model.AgentRunRecord{Run: model.AgentRun{
		ID: 11, UserID: 7, ConversationID: 3, LeaseOwner: "lease-test", Status: model.AgentRunStatusExecutingTool,
	}}}, Call: ToolCall{CallID: "provider_call_1", Name: "generate_image", OutputItemID: "item_1", Arguments: json.RawMessage(imageToolTestArgs)}}
	in.ExecutionID = runToolExecutionID(in.Claim.Run.ID, in.Call.CallID)
	return in
}

func TestAgentImageToolSchemaUsesPortableStrictKeywords(t *testing.T) {
	params, schemas, err := buildResponsesParams(ResponsesRequest{
		ModelID:    "test-model",
		InputItems: []json.RawMessage{json.RawMessage(`{"type":"message","role":"user","content":"design"}`)},
		Tools:      []ToolDefinition{ImageToolDefinition()},
	})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"strict":true`) || schemas["generate_image"].properties["generate_count"].(map[string]any)["maximum"] == nil {
		t.Fatal("strict mode or local tool constraints were removed")
	}
	for _, key := range []string{"minimum", "maximum", "minLength", "maxLength", "maxItems"} {
		if strings.Contains(string(body), `"`+key+`":`) {
			t.Errorf("provider request includes unsupported strict keyword %s", key)
		}
	}
}

func TestAgentImageToolStrictArguments(t *testing.T) {
	in := imageToolTestInvocation()
	if _, _, err := buildResponsesParams(ResponsesRequest{ModelID: "test-model", InputItems: []json.RawMessage{json.RawMessage(`{"type":"message","role":"user","content":"design"}`)}, Tools: []ToolDefinition{ImageToolDefinition()}}); err != nil {
		t.Fatalf("actual Responses tool schema rejected: %v", err)
	}
	args, err := parseImageToolArguments(in.Call.Arguments, in)
	if err != nil || args.GenerateCount != 1 || args.DesignBrief.Floors == nil || *args.DesignBrief.Floors != 2 {
		t.Fatalf("valid args rejected: %v", err)
	}
	longChinese := strings.Replace(imageToolTestArgs, "根据设计需求生成效果图", strings.Repeat("中", 2000), 1)
	if _, err := parseImageToolArguments(json.RawMessage(longChinese), in); err != nil {
		t.Fatal("schema-valid Chinese instruction rejected by byte limit")
	}
	invalid := map[string]string{
		"unknown URL":          strings.Replace(imageToolTestArgs, `"aspect_ratio":`, `"url":"https://example.com/private","aspect_ratio":`, 1),
		"duplicate count":      strings.Replace(imageToolTestArgs, `"generate_count":1`, `"generate_count":1,"generate_count":2`, 1),
		"fractional count":     strings.Replace(imageToolTestArgs, `"generate_count":1`, `"generate_count":1.5`, 1),
		"exponent count":       strings.Replace(imageToolTestArgs, `"generate_count":1`, `"generate_count":1e0`, 1),
		"count coercion":       strings.Replace(imageToolTestArgs, `"generate_count":1`, `"generate_count":"1"`, 1),
		"invalid floors":       strings.Replace(imageToolTestArgs, `"floors":2`, `"floors":100`, 1),
		"over budget":          strings.Replace(imageToolTestArgs, `"generate_count":1`, `"generate_count":4`, 1),
		"nullable boolean":     strings.Replace(imageToolTestArgs, `"preserve_structure":true`, `"preserve_structure":null`, 1),
		"empty instruction":    strings.Replace(imageToolTestArgs, `根据设计需求生成效果图`, `  `, 1),
		"arbitrary attachment": strings.Replace(imageToolTestArgs, `"reference_attachment_ids":[]`, `"reference_attachment_ids":["att_11111111111111111111111111111111"]`, 1),
		"source substitution":  strings.Replace(imageToolTestArgs, `"source_artifact_id":null`, `"source_artifact_id":"art_11111111111111111111111111111111"`, 1),
		"no edit source":       strings.Replace(imageToolTestArgs, `"text_to_image"`, `"image_to_image"`, 1),
		"bad ratio":            strings.Replace(imageToolTestArgs, `"16:9"`, `"999:1"`, 1),
	}
	for name, raw := range invalid {
		t.Run(name, func(t *testing.T) {
			if _, err := parseImageToolArguments(json.RawMessage(raw), in); !errors.Is(err, ErrImageToolInvalid) {
				t.Fatalf("unsafe args accepted: %v", err)
			}
		})
	}
	in.AttachmentIDs = []string{"att_11111111111111111111111111111111"}
	in.SourceArtifactID = "art_22222222222222222222222222222222"
	raw := strings.ReplaceAll(imageToolTestArgs, `"text_to_image"`, `"image_to_image"`)
	raw = strings.Replace(raw, `"source_artifact_id":null`, `"source_artifact_id":"`+in.SourceArtifactID+`"`, 1)
	raw = strings.Replace(raw, `"reference_attachment_ids":[]`, `"reference_attachment_ids":["`+in.AttachmentIDs[0]+`"]`, 1)
	if _, err := parseImageToolArguments(json.RawMessage(raw), in); err != nil {
		t.Fatal(err)
	}
	duplicate := strings.Replace(raw, `"reference_attachment_ids":["`+in.AttachmentIDs[0]+`"]`, `"reference_attachment_ids":["`+in.AttachmentIDs[0]+`","`+in.AttachmentIDs[0]+`"]`, 1)
	if _, err := parseImageToolArguments(json.RawMessage(duplicate), in); err == nil {
		t.Fatal("duplicate private ref accepted")
	}
}

func TestAgentImageToolPreservesReferencePricingScenes(t *testing.T) {
	for count := 0; count <= 2; count++ {
		in := imageToolTestInvocation()
		var args map[string]any
		_ = json.Unmarshal(in.Call.Arguments, &args)
		refs := []string{}
		for i := 0; i < count; i++ {
			refs = append(refs, "att_"+strings.Repeat(string(rune('a'+i)), 32))
		}
		in.AttachmentIDs = refs
		args["reference_attachment_ids"] = refs
		if count > 0 {
			args["generation_mode"] = "image_to_image"
		}
		in.Call.Arguments, _ = json.Marshal(args)
		draw := &imageToolDrawFake{}
		if _, err := NewImageToolRuntime(draw, &imageToolArtifactFake{}).Advance(context.Background(), in); err != nil {
			t.Fatal(err)
		}
		want := "ai_draw_single"
		if count > 1 {
			want = "ai_draw_multi"
		}
		if draw.last.Scene != want {
			t.Fatalf("%d references changed price scene to %s", count, draw.last.Scene)
		}
	}
}

type imageToolDrawFake struct {
	child                              *model.AIDrawTask
	getErr, createErr                  error
	createCalls, newTasks, cancelCalls int
	loseReply                          bool
	status                             string
	mu                                 *sync.Mutex
	last                               component.AIDrawCreateInput
}

func (f *imageToolDrawFake) GetOwned(context.Context, int64, string) (*model.AIDrawTask, error) {
	if f.mu != nil {
		f.mu.Lock()
		defer f.mu.Unlock()
	}
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.child == nil {
		return nil, model.ErrAIDrawNotFound
	}
	return f.child, nil
}

func (f *imageToolDrawFake) Create(_ context.Context, in component.AIDrawCreateInput) (*model.AIDrawTask, error) {
	if f.mu != nil {
		f.mu.Lock()
		defer f.mu.Unlock()
	}
	f.createCalls++
	f.last = in
	if f.createErr != nil {
		return nil, f.createErr
	}
	if f.child != nil {
		return f.child, nil
	}
	f.newTasks++
	status := f.status
	if status == "" {
		status = "pending"
	}
	runID := in.Agent.RunID
	f.child = &model.AIDrawTask{AITask: model.AITask{TaskNo: in.TaskNo, UserID: in.UserID, Status: status}, AgentRunID: &runID,
		ConversationID: in.Agent.ConversationID, ExecutionID: in.Agent.ExecutionID, ChargedStones: 5}
	if f.loseReply {
		f.loseReply = false
		return nil, errors.New("commit response lost")
	}
	return f.child, nil
}
func (f *imageToolDrawFake) CancelUnsent(context.Context, int64, string, *model.AIDrawAgentGuard) (*model.AIDrawTask, error) {
	f.cancelCalls++
	if f.child.DispatchState == "queued" {
		f.child.Status = "cancelled"
		f.child.RefundedStones = f.child.ChargedStones
	}
	return f.child, nil
}

type imageToolArtifactFake struct {
	calls int
	err   error
}

func (f *imageToolArtifactFake) EnsureFromChild(_ context.Context, in model.AgentArtifactEnsureInput) ([]model.AgentArtifactRecord, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	return []model.AgentArtifactRecord{{Artifact: model.AgentArtifact{ArtifactNo: "art_11111111111111111111111111111111", UserID: in.UserID,
		ConversationID: in.Guard.ConversationID, VersionNo: 1, ArtifactType: "image", ChildAITaskNo: in.ChildTaskNo, ObjectKey: "private/raw-key"},
		Metadata: model.AgentArtifactMetadata{Raw: model.AgentStoredObject{ObjectKey: "private/raw-key"}}}}, nil
}

func TestAgentImageToolLostReplyAndArtifactRetry(t *testing.T) {
	in := imageToolTestInvocation()
	draw := &imageToolDrawFake{loseReply: true}
	artifacts := &imageToolArtifactFake{}
	runtime := NewImageToolRuntime(draw, artifacts)
	if _, err := runtime.Advance(context.Background(), in); err == nil {
		t.Fatal("lost commit reply must park")
	}
	out, err := runtime.Advance(context.Background(), in)
	if err != nil || out.Status != "pending" || out.ChildTaskNo == "" || draw.newTasks != 1 {
		t.Fatalf("recovery duplicated or failed: %+v %v", out, err)
	}
	if draw.last.Agent.RequestDigest == "" || draw.last.Scene != "ai_draw_single" || !draw.last.PreparedPrompt {
		t.Fatal("trusted metadata missing")
	}
	in.ChildTaskNo = out.ChildTaskNo
	draw.child.Status = "success"
	artifacts.err = errors.New("metadata transaction unavailable")
	if _, err := runtime.Advance(context.Background(), in); err == nil {
		t.Fatal("artifact failure must park")
	}
	artifacts.err = nil
	out, err = runtime.Advance(context.Background(), in)
	if err != nil || out.Status != "completed" || draw.newTasks != 1 || artifacts.calls != 2 {
		t.Fatalf("artifact recovery regenerated: %+v %v", out, err)
	}
	if strings.Contains(string(out.Output), "raw-key") || strings.Contains(string(out.Output), "object_key") {
		t.Fatal("private storage escaped tool output")
	}
}

func TestAgentImageToolKnownRejectionVersusUnknownChild(t *testing.T) {
	in := imageToolTestInvocation()
	for _, tc := range []struct {
		err  error
		code string
	}{
		{model.ErrInsufficientStones, "insufficient_stones"}, {model.ErrAIDrawQuota, "image_limit_exceeded"},
		{model.ErrAIDrawNotFound, "image_reference_unavailable"}, {model.ErrAIDrawInvalid, "image_arguments_invalid"}, {model.ErrAIDrawUnavailable, "drawing_unavailable"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			draw := &imageToolDrawFake{createErr: tc.err}
			runtime := NewImageToolRuntime(draw, &imageToolArtifactFake{})
			out, err := runtime.Advance(context.Background(), in)
			if err != nil || out.Status != "failed" || out.ErrorCode != tc.code || out.ChildTaskNo != "" {
				t.Fatalf("known no-child failure: %+v %v", out, err)
			}
			base := &imageToolDrawFake{}
			_, _ = NewImageToolRuntime(base, &imageToolArtifactFake{}).Advance(context.Background(), in)
			draw.child = base.child
			if _, err := runtime.Advance(context.Background(), in); err == nil {
				t.Fatal("active child was erased by rejection")
			}
		})
	}
	draw := &imageToolDrawFake{createErr: errors.New("unknown database result")}
	if _, err := NewImageToolRuntime(draw, &imageToolArtifactFake{}).Advance(context.Background(), in); err == nil {
		t.Fatal("unknown outcome failed closed as terminal")
	}
}

func TestAgentImageToolCancellationAndImmutableMismatch(t *testing.T) {
	for _, state := range []string{"queued", "request_sent", "uncertain"} {
		t.Run(state, func(t *testing.T) {
			in := imageToolTestInvocation()
			draw := &imageToolDrawFake{}
			runtime := NewImageToolRuntime(draw, &imageToolArtifactFake{})
			_, _ = runtime.Advance(context.Background(), in)
			draw.child.DispatchState = state
			in.CancelRequested = true
			out, err := runtime.Advance(context.Background(), in)
			want := "pending"
			if state == "queued" {
				want = "cancelled"
			}
			if err != nil || out.Status != want || draw.newTasks != 1 || draw.cancelCalls != 1 {
				t.Fatalf("unsafe cancel: %+v %v", out, err)
			}
		})
	}
	in := imageToolTestInvocation()
	draw := &imageToolDrawFake{}
	runtime := NewImageToolRuntime(draw, &imageToolArtifactFake{})
	_, _ = runtime.Advance(context.Background(), in)
	in.Call.Arguments = json.RawMessage(`{}`)
	if _, err := runtime.Advance(context.Background(), in); err == nil {
		t.Fatal("malformed replay killed known child")
	}
	if draw.createCalls != 1 {
		t.Fatal("invalid replay invoked creation")
	}
	in = imageToolTestInvocation()
	in.ChildTaskNo = "other_task"
	if _, err := runtime.Advance(context.Background(), in); err == nil {
		t.Fatal("child substitution accepted")
	}
	in = imageToolTestInvocation()
	in.CancelRequested = true
	draw = &imageToolDrawFake{}
	out, err := NewImageToolRuntime(draw, &imageToolArtifactFake{}).Advance(context.Background(), in)
	if err != nil || out.Status != "cancelled" || draw.createCalls != 0 {
		t.Fatal("cancel created child")
	}
}

func TestAgentImageArtifactDescriptionBoundedUTF8(t *testing.T) {
	value := imageArtifactDescription(strings.Repeat("设计需求", 2000))
	if len(value) > 2048 || !utf8.ValidString(value) || !strings.HasSuffix(value, "…") {
		t.Fatal("unbounded/invalid artifact description")
	}
}
