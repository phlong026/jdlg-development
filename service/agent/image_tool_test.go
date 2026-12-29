package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"service/component"
	"service/model"
)

const imageToolTestArgs = `{"design_brief":{"building_type":"villa","floors":2,"style":"现代中式","exterior_material":"石材","roof":"坡屋顶","preserve_structure":true},"reference_attachment_ids":[],"source_artifact_id":null,"generation_mode":"text_to_image","aspect_ratio":"16:9","generate_count":1,"user_instructions":"根据设计需求生成效果图","purpose":null,"step_name":null,"internal_references":null}`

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

func TestAgentImageToolMapsPriceChangeAndHonorsCancellation(t *testing.T) {
	in := imageToolTestInvocation()
	out, err := NewImageToolRuntime(&imageToolDrawFake{createErr: model.ErrAIDrawPriceChanged}, &imageToolArtifactFake{}).Advance(context.Background(), in)
	if err != nil || out.Status != "failed" || out.ErrorCode != "drawing_price_changed" {
		t.Fatalf("price change must be a fixed business result: %+v %v", out, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	draw := &imageToolDrawFake{}
	if _, err := NewImageToolRuntime(draw, &imageToolArtifactFake{}).Advance(ctx, in); !errors.Is(err, context.Canceled) || draw.createCalls != 0 {
		t.Fatalf("cancelled first execution created a child: err=%v calls=%d", err, draw.createCalls)
	}
}

func TestAgentImageToolDesignTargetPinsReferenceStyleAndLabel(t *testing.T) {
	ref := imageToolInternalRef(7, 3, 41)
	var args map[string]any
	_ = json.Unmarshal([]byte(imageToolTestArgs), &args)
	args["generation_mode"] = "image_to_image"
	args["purpose"] = "room_render"
	args["step_name"] = "D1P1R1"
	args["internal_references"] = []any{ref}
	in := imageToolTestInvocation()
	in.Call.Arguments, _ = json.Marshal(args)
	in.Assets = ownedAssetsFake{}
	in.DesignTarget = &DesignTarget{ID: "D1P1R1", Kind: "room_render", Label: "一层·生活阳台", Reference: ref, UnitStones: 9,
		Style: json.RawMessage(`{"name":"现代自然","materials":["原木","亚麻"],"lighting":"暖光","furniture_language":"低矮留白","description":"自然克制"}`)}
	draw := &imageToolDrawFake{}
	if _, err := NewImageToolRuntime(draw, &imageToolArtifactFake{}).Advance(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if draw.last.Scene != "ai_draw_single" || draw.last.Payload["agent_step_name"] != "一层·生活阳台" || draw.last.Payload["agent_target_reference_index"] != 0 {
		t.Fatalf("target metadata not fixed by server: %+v", draw.last)
	}
	prompt, _ := draw.last.Payload["prompt"].(string)
	for _, want := range []string{"现代自然", "原木", "暖光", "低矮留白", "自然克制"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("style card missing %q from prompt: %s", want, prompt)
		}
	}

	// The model cannot attach another image and silently switch a target from
	// the approved single-reference price scene to the multi-reference scene.
	in.AttachmentIDs = []string{"att_" + strings.Repeat("a", 32)}
	args["reference_attachment_ids"] = in.AttachmentIDs
	in.Call.Arguments, _ = json.Marshal(args)
	out, err := NewImageToolRuntime(&imageToolDrawFake{}, &imageToolArtifactFake{}).Advance(context.Background(), in)
	if err != nil || out.ErrorCode != "image_arguments_invalid" {
		t.Fatalf("extra target reference changed scope: %+v %v", out, err)
	}
}

func TestAgentImageToolReplayDoesNotNeedDeletedInternalAsset(t *testing.T) {
	ref := imageToolInternalRef(7, 3, 43)
	var args map[string]any
	_ = json.Unmarshal([]byte(imageToolTestArgs), &args)
	args["generation_mode"] = "image_to_image"
	args["purpose"] = "color_plan"
	args["step_name"] = "D1P1"
	args["internal_references"] = []any{ref}
	in := imageToolTestInvocation()
	in.Call.Arguments, _ = json.Marshal(args)
	in.Assets = ownedAssetsFake{}
	in.DesignTarget = &DesignTarget{ID: "D1P1", Kind: "color_plan", Label: "一层彩平", Reference: ref, UnitStones: 9}
	draw := &imageToolDrawFake{}
	runtime := NewImageToolRuntime(draw, &imageToolArtifactFake{})
	if _, err := runtime.Advance(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	draw.child.Status = "success"
	in.Assets = unavailableImageAssets{}
	out, err := runtime.Advance(context.Background(), in)
	if err != nil || out.Status != "completed" || draw.newTasks != 1 {
		t.Fatalf("replay should reconcile child without deleted source: %+v %v", out, err)
	}
}

type unavailableImageAssets struct{}

func (unavailableImageAssets) Put(context.Context, int64, int64, string, []byte) (model.AgentInternalObject, error) {
	return model.AgentInternalObject{}, ErrUnavailable
}
func (unavailableImageAssets) GetOwned(context.Context, int64, int64, model.AgentInternalObject) ([]byte, error) {
	return nil, ErrUnavailable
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

func TestAgentImageToolStopsUncertainSpatialRepairOnly(t *testing.T) {
	for _, mode := range []string{"ordinary", "room", "patch"} {
		t.Run(mode, func(t *testing.T) {
			in := imageToolTestInvocation()
			ref := imageToolInternalRef(7, 3, 11)
			in.SourceArtifactID, in.Assets = "art_"+repeatHex('c'), ownedAssetsFake{}
			in.DesignTarget = &DesignTarget{ID: "D1P1R1", Kind: "room_render", Label: "一层·卧室", Previous: in.SourceArtifactID, Reference: ref, UnitStones: 5,
				Box: analyzePlanBox{X: 5, Y: 10, Width: 30, Height: 40}}
			if mode != "ordinary" {
				in.SpatialParent = publishedDesignNo
			}
			if mode == "patch" {
				in.DesignTarget.RepairBox = &model.AgentImageRegion{X: 10, Y: 10, Width: 20, Height: 20}
			}
			var args map[string]any
			if err := json.Unmarshal([]byte(imageToolTestArgs), &args); err != nil {
				t.Fatal(err)
			}
			args["step_name"], args["purpose"], args["generation_mode"] = "D1P1R1", "room_render", "image_to_image"
			args["source_artifact_id"], args["internal_references"] = in.SourceArtifactID, []any{ref}
			in.Call.Arguments, _ = json.Marshal(args)
			draw, artifacts := &imageToolDrawFake{status: "processing"}, &imageToolArtifactFake{}
			runtime := NewImageToolRuntime(draw, artifacts)
			if mode == "patch" {
				in.DesignTarget.roomGuidanceRequired = true
				out, err := runtime.Advance(context.Background(), in)
				if err != nil || out.Status != "failed" || out.ErrorCode != "room_plan_unclear" || draw.createCalls != 0 {
					t.Fatalf("a new repair requires its bound room guidance: %+v, %v", out, err)
				}
				in.DesignTarget.roomGuidance = "水槽与灶台分墙布置"
			}
			started, err := runtime.Advance(context.Background(), in)
			in.DesignTarget.roomGuidance = "" // an already accepted child must still be reconciled
			if err != nil || started.Status != "pending" || draw.child == nil {
				t.Fatal("admission", err)
			}
			in.ChildTaskNo = started.ChildTaskNo
			draw.child.DispatchState = "request_sent"
			if out, err := runtime.Advance(context.Background(), in); err != nil || out.Status != "pending" {
				t.Fatal("live request was interrupted", err)
			}
			draw.child.DispatchState = "uncertain"
			out, err := runtime.Advance(context.Background(), in)
			if err != nil || out.ChildTaskNo != in.ChildTaskNo || draw.newTasks != 1 || draw.cancelCalls != 0 || draw.child.RefundedStones != 0 || artifacts.calls != 0 {
				t.Fatalf("lost or modified unreconciled child: %+v %v", out, err)
			}
			if mode == "ordinary" {
				if out.Status != "pending" {
					t.Fatal("ordinary edit status changed")
				}
			} else if out.Status != "failed" || out.ErrorCode != "provider_outcome_unknown" || out.ErrorMessage == "" {
				t.Fatalf("must stop instead of polling or redrawing: %+v", out)
			}
		})
	}
}

func TestAgentImageArtifactDescriptionBoundedUTF8(t *testing.T) {
	value := imageArtifactDescription(strings.Repeat("设计需求", 2000))
	if len(value) > 2048 || !utf8.ValidString(value) || !strings.HasSuffix(value, "…") {
		t.Fatal("unbounded/invalid artifact description")
	}
}

// --- T2.4b: optional fields for multi-step tools (purpose / step name / internal refs) ---

func imageToolInternalRef(userID, conversationID int64, seed byte) model.AgentInternalObject {
	data := []byte{seed, 1, 2, 3}
	sum := sha256.Sum256(data)
	return model.AgentInternalObject{
		ObjectKey: model.AgentInternalObjectKey(userID, conversationID, hex.EncodeToString(sum[:]), "image/png"),
		Size:      int64(len(data)), MIMEType: "image/png", SHA256: hex.EncodeToString(sum[:]),
	}
}

// ownedAssetsFake owns exactly the objects returned by imageToolInternalRef.
type ownedAssetsFake struct{}

func (ownedAssetsFake) Put(context.Context, int64, int64, string, []byte) (model.AgentInternalObject, error) {
	return model.AgentInternalObject{}, ErrUnavailable
}
func (ownedAssetsFake) GetOwned(_ context.Context, userID, conversationID int64, object model.AgentInternalObject) ([]byte, error) {
	if model.ValidateAgentInternalObject(object, userID, conversationID) != nil {
		return nil, model.ErrAgentInternalObjectInvalid
	}
	return []byte{1, 2, 3, 4}, nil
}

func TestAgentImageToolExtendedArgumentsAreOptional(t *testing.T) {
	in := imageToolTestInvocation()
	args, err := parseImageToolArguments(in.Call.Arguments, in)
	if err != nil || args.Purpose != "" || args.StepName != "" || len(args.InternalReferences) != 0 {
		t.Fatalf("old arguments changed meaning: %+v %v", args, err)
	}

	ref := imageToolInternalRef(7, 3, 1)
	var base map[string]any
	_ = json.Unmarshal([]byte(imageToolTestArgs), &base)
	base["purpose"] = "color_plan"
	base["step_name"] = "彩平·一层"
	base["internal_references"] = []any{ref}
	base["generation_mode"] = "image_to_image"
	raw, _ := json.Marshal(base)
	in = imageToolTestInvocation()
	in.Assets = ownedAssetsFake{}
	parsed, err := parseImageToolArguments(raw, in)
	if err != nil || parsed.Purpose != "color_plan" || parsed.StepName != "彩平·一层" || len(parsed.InternalReferences) != 1 {
		t.Fatalf("extended args rejected: %+v %v", parsed, err)
	}
}

func TestAgentImageToolStepNameCharacterLimit(t *testing.T) {
	in := imageToolTestInvocation()
	for _, tc := range []struct {
		name  string
		valid bool
	}{
		{"一层客厅效果图", true}, {strings.Repeat("层", 16), true}, {strings.Repeat("层", 17), false},
		{"客厅\n图", false}, {"厨\t房", false}, {"主\x00卧", false},
	} {
		name, err := json.Marshal(tc.name)
		if err != nil {
			t.Fatal(err)
		}
		raw := strings.Replace(imageToolTestArgs, `"step_name":null`, `"step_name":`+string(name), 1)
		args, err := parseImageToolArguments(json.RawMessage(raw), in)
		if tc.valid && (err != nil || args.StepName != tc.name) {
			t.Errorf("valid step name %q rejected or changed: %v", tc.name, err)
		} else if !tc.valid && !errors.Is(err, ErrImageToolInvalid) {
			t.Errorf("invalid step name %q accepted: %v", tc.name, err)
		}
	}
}

func TestAgentImageToolExtendedArgumentsStrictAndOwned(t *testing.T) {
	ref := imageToolInternalRef(7, 3, 1)
	foreign := imageToolInternalRef(8, 3, 2)
	build := func(mutate func(map[string]any)) json.RawMessage {
		var base map[string]any
		_ = json.Unmarshal([]byte(imageToolTestArgs), &base)
		base["purpose"] = "color_plan"
		base["internal_references"] = []any{ref}
		mutate(base)
		raw, _ := json.Marshal(base)
		return raw
	}
	for name, raw := range map[string]json.RawMessage{
		"bad_purpose":       build(func(m map[string]any) { m["purpose"] = "hack" }),
		"foreign_internal":  build(func(m map[string]any) { m["internal_references"] = []any{foreign} }),
		"step_too_long":     build(func(m map[string]any) { m["step_name"] = strings.Repeat("层", 20) }),
		"too_many_internal": build(func(m map[string]any) { m["internal_references"] = []any{ref, ref, ref, ref, ref, ref} }),
	} {
		in := imageToolTestInvocation()
		in.Assets = ownedAssetsFake{}
		if _, err := parseImageToolArguments(raw, in); !errors.Is(err, ErrImageToolInvalid) {
			t.Fatalf("%s accepted: %v", name, err)
		}
	}
}

func TestAgentImageToolReplaySyntaxSkipsDeletedAssetLookup(t *testing.T) {
	ref := imageToolInternalRef(7, 3, 1)
	var base map[string]any
	_ = json.Unmarshal([]byte(imageToolTestArgs), &base)
	base["purpose"] = "color_plan"
	base["generation_mode"] = "image_to_image"
	base["internal_references"] = []any{ref}
	raw, _ := json.Marshal(base)
	in := imageToolTestInvocation()
	in.Assets = nil
	in.SkipInternalReferenceLookup = true
	parsed, err := parseImageToolArguments(raw, in)
	if err != nil || len(parsed.InternalReferences) != 1 {
		t.Fatalf("replay syntax rejected after asset deletion: %+v %v", parsed, err)
	}
}

func TestAgentImageToolDigestIncludesInternalReferences(t *testing.T) {
	in := imageToolTestInvocation()
	in.Assets = ownedAssetsFake{}
	base, err := parseImageToolArguments(in.Call.Arguments, in)
	if err != nil {
		t.Fatal(err)
	}
	ref := imageToolInternalRef(7, 3, 1)
	var extended map[string]any
	_ = json.Unmarshal([]byte(imageToolTestArgs), &extended)
	extended["internal_references"] = []any{ref}
	extended["generation_mode"] = "image_to_image"
	raw, _ := json.Marshal(extended)
	withRef, err := parseImageToolArguments(raw, in)
	if err != nil {
		t.Fatal(err)
	}
	// A replay must not reuse a paid child when the internal reference changes.
	if base.digest() == withRef.digest() {
		t.Fatal("internal reference not included in the request digest")
	}
}

func TestAgentImageToolGuardCarriesInternalReferencesAndPricing(t *testing.T) {
	ref := imageToolInternalRef(7, 3, 1)
	var base map[string]any
	_ = json.Unmarshal([]byte(imageToolTestArgs), &base)
	base["internal_references"] = []any{ref}
	base["generation_mode"] = "image_to_image" // the stored page is the底图
	raw, _ := json.Marshal(base)
	in := imageToolTestInvocation()
	in.Assets = ownedAssetsFake{}
	in.Call.Arguments = raw
	draw := &imageToolDrawFake{}
	if _, err := NewImageToolRuntime(draw, &imageToolArtifactFake{}).Advance(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if draw.last.Agent == nil || len(draw.last.Agent.InternalReferences) != 1 || draw.last.Agent.InternalReferences[0] != ref {
		t.Fatalf("internal references not carried to billing guard: %+v", draw.last.Agent)
	}
	// One stored file + zero uploads is still the single-image price.
	if draw.last.Scene != "ai_draw_single" {
		t.Fatalf("internal reference changed pricing scene to %s", draw.last.Scene)
	}
	// Replaying the same call must not create a second paid child.
	if _, err := NewImageToolRuntime(draw, &imageToolArtifactFake{}).Advance(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if draw.newTasks != 1 {
		t.Fatalf("replay created %d paid children", draw.newTasks)
	}
}

func TestAgentImageToolTwoReferencesUseMultiPricing(t *testing.T) {
	ref := imageToolInternalRef(7, 3, 1)
	var base map[string]any
	_ = json.Unmarshal([]byte(imageToolTestArgs), &base)
	// Two stored references are passed to the provider as real reference images.
	base["internal_references"] = []any{ref, imageToolInternalRef(7, 3, 2)}
	base["generation_mode"] = "image_to_image"
	raw, _ := json.Marshal(base)
	in := imageToolTestInvocation()
	in.Assets = ownedAssetsFake{}
	in.Call.Arguments = raw
	draw := &imageToolDrawFake{}
	if _, err := NewImageToolRuntime(draw, &imageToolArtifactFake{}).Advance(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if draw.last.Scene != "ai_draw_multi" {
		t.Fatalf("two internal references must use multi pricing, got %s", draw.last.Scene)
	}
}

func TestAgentImageToolRecordsResultsInTaskProgress(t *testing.T) {
	in := imageToolTestInvocation()
	// A completed child with a stored artifact.
	draw := &imageToolDrawFake{}
	draw.child = &model.AIDrawTask{AITask: model.AITask{TaskNo: model.AgentDrawTaskNo(in.ExecutionID), UserID: 7, Status: "success"},
		AgentRunID: &[]int64{11}[0], ConversationID: 3, ExecutionID: in.ExecutionID, ChargedStones: 7}
	draw.child.Status = "success"
	// Arguments need purpose/step_name so the plan can label the result.
	var args map[string]any
	_ = json.Unmarshal([]byte(imageToolTestArgs), &args)
	args["purpose"] = "color_plan"
	args["step_name"] = "彩平·一层"
	raw, _ := json.Marshal(args)
	in.Call.Arguments = raw
	tasks := &taskStateFake{}
	in.Tasks, in.TaskClaim = tasks, model.AgentTaskUpdate{RunID: 11, UserID: 7, ConversationID: 3}
	out, err := NewImageToolRuntime(draw, &imageToolArtifactFake{}).Advance(context.Background(), in)
	if err != nil || out.Status != "completed" {
		t.Fatalf("advance: %+v %v", out, err)
	}
	if len(tasks.claims) != 1 || len(tasks.state.Plan) == 0 {
		t.Fatalf("result not recorded in progress: claims=%d plan=%s", len(tasks.claims), tasks.state.Plan)
	}
	var plan struct {
		Images []struct {
			ArtifactID string `json:"artifact_id"`
			Purpose    string `json:"purpose"`
			StepName   string `json:"step_name"`
		} `json:"images"`
	}
	_ = json.Unmarshal(tasks.state.Plan, &plan)
	if len(plan.Images) != 1 || plan.Images[0].Purpose != "color_plan" || plan.Images[0].StepName != "彩平·一层" || plan.Images[0].ArtifactID == "" {
		t.Fatalf("plan images: %s", tasks.state.Plan)
	}
}

func TestAgentImageToolWithoutTasksStillCompletes(t *testing.T) {
	in := imageToolTestInvocation()
	draw := &imageToolDrawFake{}
	draw.child = &model.AIDrawTask{AITask: model.AITask{TaskNo: model.AgentDrawTaskNo(in.ExecutionID), UserID: 7, Status: "success"},
		AgentRunID: &[]int64{11}[0], ConversationID: 3, ExecutionID: in.ExecutionID, ChargedStones: 7}
	out, err := NewImageToolRuntime(draw, &imageToolArtifactFake{}).Advance(context.Background(), in)
	if err != nil || out.Status != "completed" {
		t.Fatalf("legacy run without task progress broke: %+v %v", out, err)
	}
}
