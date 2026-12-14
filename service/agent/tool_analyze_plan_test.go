package agent

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"service/model"
)

// planToolFakeModel answers a model call with a scripted strict-JSON result.
type planToolFakeModel struct {
	calls  []ModelJSONCall
	answer string
	err    error
}

func (m *planToolFakeModel) JSON(_ context.Context, call ModelJSONCall) (json.RawMessage, error) {
	m.calls = append(m.calls, call)
	if m.err != nil {
		return nil, m.err
	}
	return json.RawMessage(m.answer), nil
}

func analyzePlanArgs(t *testing.T, page int, refs string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"page": page, "reference": json.RawMessage(refs)})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestAnalyzePlanDefinitionAndArguments(t *testing.T) {
	if defs := NewAnalyzePlanTool().Definitions(); len(defs) != 1 || defs[0].Name != "analyze_plan" {
		t.Fatalf("definition: %+v", defs)
	}
	tool := NewAnalyzePlanTool()
	layer := `[{"text":"一层平面图","cx":50,"cy":95}]`
	for name, tc := range map[string]struct {
		args  string
		valid bool
	}{
		"one_page":    {`{"page":1,"reference":` + testRefJSON(t) + `,"text_layer":` + layer + `}`, true},
		"zero_page":   {`{"page":0,"reference":` + testRefJSON(t) + `,"text_layer":` + layer + `}`, false},
		"too_many":    {`{"page":501,"reference":` + testRefJSON(t) + `,"text_layer":` + layer + `}`, false},
		"bad_coord":   {`{"page":1,"reference":` + testRefJSON(t) + `,"text_layer":[{"text":"x","cx":150,"cy":0}]}`, false},
		"extra_field": {`{"page":1,"url":"https://evil"}`, false},
		"not_object":  {`[]`, false},
	} {
		_, err := tool.parse(json.RawMessage(tc.args))
		if tc.valid && err != nil || !tc.valid && err == nil {
			t.Fatalf("%s: valid=%v err=%v", name, tc.valid, err)
		}
	}
}

// analyseTestRef stores a page image and returns its reference.
func testRefJSON(t *testing.T) string {
	t.Helper()
	ref, err := newInternalAssetsFake().Put(context.Background(), 1, 1, "image/png", thumbnailTestImage(t, 8, 8, "png"))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(ref)
	return string(raw)
}

func analyseTestRef(t *testing.T, store *internalAssetsFake, userID, conversationID int64) model.AgentInternalObject {
	t.Helper()
	ref, err := store.Put(context.Background(), userID, conversationID, "image/png", thumbnailTestImage(t, 48, 32, "png"))
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func analyseTestInvocation(t *testing.T, page int, store *internalAssetsFake, userID, conversationID int64) (ToolInvocation, model.AgentInternalObject) {
	t.Helper()
	ref := analyseTestRef(t, store, userID, conversationID)
	refJSON, _ := json.Marshal(ref)
	raw := json.RawMessage(`{"page":` + strconv.Itoa(page) + `,"reference":` + string(refJSON) + `,"text_layer":[{"text":"一层平面图","cx":50,"cy":95}]}`)
	return ToolInvocation{
		Call:      ToolCall{Name: "analyze_plan", CallID: "call_1", Arguments: raw},
		Claim:     model.AgentRunClaim{AgentRunRecord: model.AgentRunRecord{Run: model.AgentRun{ID: 9, UserID: userID, ConversationID: conversationID}}},
		Assets:    store,
		Tasks:     &taskStateFake{},
		TaskClaim: model.AgentTaskUpdate{RunID: 9, UserID: userID, ConversationID: conversationID},
	}, ref
}

func TestAnalyzePlanToolRecognisesAndSavesCleanedSpaces(t *testing.T) {
	const answer = `{"is_floor_plan":true,"floor_name":"一层","title_text":"一层平面图","plan_area":{"x":21,"y":16.9,"width":60.7,"height":64.2},
		"spaces":[
			{"name":"未命名","category":"stairs","has_label":false,"bbox":{"x":22.3,"y":18.5,"width":5.6,"height":18.6}},
			{"name":"未命名","category":"elevator","has_label":false,"bbox":{"x":27.5,"y":24.8,"width":10.1,"height":12.2}},
			{"name":"冰箱","category":"appliance","has_label":true,"bbox":{"x":52.9,"y":29,"width":3,"height":3.7}},
			{"name":"厨房","category":"kitchen","has_label":true,"bbox":{"x":53,"y":18.5,"width":26.5,"height":11.1}},
			{"name":"入户大堂","category":"entrance_hall","has_label":true,"bbox":{"x":22.3,"y":37.1,"width":19.6,"height":27.9}},
			{"name":"未命名","category":"outdoor","has_label":false,"bbox":{"x":22.3,"y":65.1,"width":19.5,"height":11.4}}
		]}`
	store := newInternalAssetsFake()
	inv, ref := analyseTestInvocation(t, 1, store, 41, 50)
	tasks := inv.Tasks.(*taskStateFake)
	modelCall := &planToolFakeModel{answer: answer}
	inv.Model = modelCall
	tool := NewAnalyzePlanTool()
	out, err := tool.Advance(context.Background(), inv)
	if err != nil || out.Status != "completed" || !json.Valid(out.Output) {
		t.Fatalf("advance: %+v %v", out, err)
	}
	// The analysis used the stored page image and its text-layer coordinates,
	// paid for through the run's metered model caller.
	if len(modelCall.calls) != 1 || !strings.Contains(string(modelCall.calls[0].Instructions), "文字层") || len(modelCall.calls[0].UserContent) != 2 {
		t.Fatalf("model call did not carry the page and text layer: %+v", modelCall.calls)
	}
	if len(tasks.claims) != 1 || len(tasks.state.Plan) == 0 {
		t.Fatalf("plan not saved to task progress: claims=%d state=%+v", len(tasks.claims), tasks.state)
	}
	var plan struct {
		Pages []struct {
			Page   int    `json:"page"`
			Floor  string `json:"floor_name"`
			Spaces []struct {
				Name     string `json:"name"`
				Category string `json:"category"`
			} `json:"spaces"`
		} `json:"pages"`
	}
	if err := json.Unmarshal(tasks.state.Plan, &plan); err != nil || len(plan.Pages) != 1 || plan.Pages[0].Floor != "一层" {
		t.Fatalf("saved plan: %s %v", tasks.state.Plan, err)
	}
	// Code post-processing excludes stairs, elevator, appliances and outdoor
	// spaces but keeps real rooms.
	names := map[string]bool{}
	for _, s := range plan.Pages[0].Spaces {
		names[s.Name] = true
	}
	if !names["厨房"] || !names["入户大堂"] || names["冰箱"] || names["未命名"] {
		t.Fatalf("spaces not cleaned: %v", names)
	}
	// The image reference itself never goes into the tool output.
	if strings.Contains(string(out.Output), ref.ObjectKey) || strings.Contains(string(out.Output), "data:image") {
		t.Fatalf("private reference leaked into output: %s", out.Output)
	}
}

func TestAnalyzePlanToolRefusesForeignAndUnstoredReferences(t *testing.T) {
	const answer = `{"is_floor_plan":true,"floor_name":"一层","title_text":"","plan_area":{"x":0,"y":0,"width":1,"height":1},"spaces":[]}`
	for _, name := range []string{"other_user", "never_stored"} {
		t.Run(name, func(t *testing.T) {
			store := newInternalAssetsFake()
			inv, _ := analyseTestInvocation(t, 1, store, 41, 50)
			inv.Model = &planToolFakeModel{answer: answer}
			var ref model.AgentInternalObject
			if name == "other_user" {
				ref = analyseTestRef(t, newInternalAssetsFake(), 42, 50)
			} else {
				ref = analyseTestRef(t, store, 41, 50)
				ref.SHA256 = strings.Repeat("a", 64)
			}
			raw, _ := json.Marshal(map[string]any{"page": 1, "reference": ref, "text_layer": []map[string]any{{"text": "一层平面图", "cx": 50.0, "cy": 95.0}}})
			inv.Call.Arguments = raw
			out, err := NewAnalyzePlanTool().Advance(context.Background(), inv)
			if err != nil || out.Status != "failed" || out.ErrorCode != "image_arguments_invalid" {
				t.Fatalf("%s: %+v %v", name, out, err)
			}
		})
	}
}

func TestAnalyzePlanToolFailureDoesNotSave(t *testing.T) {
	store := newInternalAssetsFake()
	inv, _ := analyseTestInvocation(t, 1, store, 41, 50)
	tasks := inv.Tasks.(*taskStateFake)
	inv.Model = &planToolFakeModel{err: ErrModelCallLimit}
	out, err := NewAnalyzePlanTool().Advance(context.Background(), inv)
	if err != nil || out.Status != "failed" || out.ErrorCode != "model_call_limit" || len(tasks.claims) != 0 {
		t.Fatalf("failed analysis saved state: %+v %v claims=%d", out, err, len(tasks.claims))
	}
}

func TestAnalyzePlanCleanKeepsInteriorServiceRoomsAndUnnamedBathroom(t *testing.T) {
	result := analyzePlanClean(analyzePlanResult{Spaces: []analyzePlanRoom{
		{Name: "储物间", Category: "storage", HasLabel: true, BBox: analyzePlanBox{X: 1, Y: 1, Width: 10, Height: 10}},
		{Name: "生活阳台", Category: "balcony", HasLabel: true, BBox: analyzePlanBox{X: 12, Y: 1, Width: 10, Height: 10}},
		{Name: "洗衣房", Category: "laundry", HasLabel: true, BBox: analyzePlanBox{X: 23, Y: 1, Width: 10, Height: 10}},
		{Name: "未命名", Category: "bathroom", BBox: analyzePlanBox{X: 34, Y: 1, Width: 10, Height: 10}},
		{Name: "楼梯", Category: "stairs", BBox: analyzePlanBox{X: 45, Y: 1, Width: 10, Height: 10}},
	}})
	got := map[string]bool{}
	for _, room := range result.Spaces {
		got[room.Name] = true
	}
	for _, name := range []string{"储物间", "生活阳台", "洗衣房", "未命名"} {
		if !got[name] {
			t.Fatalf("interior usable space was discarded: %v", got)
		}
	}
	if got["楼梯"] {
		t.Fatalf("structural non-room leaked into delivery list: %v", got)
	}
}

// TestAnalyzePlanAcceptsReferenceFromReadDocument verifies the hand-off the
// model performs: it copies the opaque page reference from read_document's
// output into analyze_plan's arguments.
func TestAnalyzePlanAcceptsReferenceFromReadDocument(t *testing.T) {
	store := newInternalAssetsFake()
	pageData := thumbnailTestImage(t, 48, 32, "png")
	ref, err := store.Put(context.Background(), 41, 50, "image/png", pageData)
	if err != nil {
		t.Fatal(err)
	}
	docOutput, _ := json.Marshal(map[string]any{"page": 1, "reference": ref, "text_layer": []any{map[string]any{"text": "一层平面图", "cx": 50.0, "cy": 95.0}}})
	var page struct {
		Reference model.AgentInternalObject `json:"reference"`
		Layer     []analyzePlanTextSpan     `json:"text_layer"`
	}
	if err := json.Unmarshal(docOutput, &page); err != nil || page.Reference.ObjectKey != ref.ObjectKey || len(page.Layer) != 1 {
		t.Fatalf("hand-off shape: %s %v", docOutput, err)
	}
	// analyze_plan's schema and parser accept exactly that object.
	args, _ := json.Marshal(map[string]any{"page": 1, "reference": page.Reference, "text_layer": page.Layer})
	tool := NewAnalyzePlanTool()
	parsed, err := tool.parse(args)
	if err != nil || parsed.page != 1 || parsed.reference != ref || len(parsed.layer) != 1 {
		t.Fatalf("analyze_plan could not read the hand-off: %+v %v", parsed, err)
	}
}
