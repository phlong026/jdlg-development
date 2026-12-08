package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"service/model"
)

const analyzePlanSchemaName = "floor_plan"

// analyzePlanSchema is the strict output schema M0 verified against the real
// gateway. Coordinates are percentages of the page image, origin top-left.
const analyzePlanSchema = `{
  "type":"object",
  "properties":{
    "is_floor_plan":{"type":"boolean"},
    "floor_name":{"type":"string","maxLength":64},
    "title_text":{"type":"string","maxLength":128},
    "plan_area":{"type":"object","properties":{"x":{"type":"number"},"y":{"type":"number"},"width":{"type":"number"},"height":{"type":"number"}},"required":["x","y","width","height"],"additionalProperties":false},
    "spaces":{"type":"array","maxItems":128,"items":{
      "type":"object",
      "properties":{
        "name":{"type":"string","maxLength":64},
        "category":{"type":"string","enum":["bedroom","living_or_reception","dining","kitchen","study","bathroom","cloakroom","storage","laundry","balcony","entrance_hall","stairs","elevator","appliance","outdoor","other"]},
        "has_label":{"type":"boolean"},
        "bbox":{"type":"object","properties":{"x":{"type":"number"},"y":{"type":"number"},"width":{"type":"number"},"height":{"type":"number"}},"required":["x","y","width","height"],"additionalProperties":false}
      },
      "required":["name","category","has_label","bbox"],"additionalProperties":false
    }}
  },
  "required":["is_floor_plan","floor_name","title_text","plan_area","spaces"],
  "additionalProperties":false
}`

const analyzePlanParameters = `{
  "type":"object",
  "properties":{
    "page":{"type":"integer","minimum":1,"maximum":500},
    "reference":{"type":"object","properties":{
      "object_key":{"type":"string"},"size":{"type":"integer"},"mime_type":{"type":"string"},"sha256":{"type":"string"}
    },"required":["object_key","size","mime_type","sha256"],"additionalProperties":false},
    "text_layer":{"type":"array","maxItems":512,"items":{"type":"object","properties":{
      "text":{"type":"string","maxLength":128},"cx":{"type":"number"},"cy":{"type":"number"}
    },"required":["text","cx","cy"],"additionalProperties":false}}
  },
  "required":["page","reference","text_layer"],
  "additionalProperties":false
}`

// analyzePlanInstructions tells the model to name rooms only from the text
// layer, which M0 proved necessary: from the image alone it misread a room.
const analyzePlanInstructions = "你是建筑平面图识别助手。坐标用占整张图宽高的百分比（0-100，原点在左上）。附图是一页建筑图纸的缩略图，消息里还有同一页文字层的全部文字及其中心位置。只依据图中可见内容和文字层作答，不要编造名称。识别：是否为平面图、楼层名、图上标题（逐字取自文字层）、平面图主体区域（不含外围尺寸标注和标题）、每一个由墙体围合的空间。名称必须逐字取自文字层里的房间名（去掉字与字之间的空格）；没有文字名称的空间 name 填「未命名」。楼梯、电梯井、设备（冰箱、洗衣机等）和室外区域也列出来并给出类别，便于后续代码排除。"

// AnalyzePlanTool recognises rooms on one rendered page through one metered
// model call, cleans the result in code, and saves it to task progress.
type AnalyzePlanTool struct{}

func NewAnalyzePlanTool() *AnalyzePlanTool { return &AnalyzePlanTool{} }

// AnalyzePlanToolSpec bounds the recognition model call.
func AnalyzePlanToolSpec() ToolSpec {
	return ToolSpec{Label: "识别平面图", Timeout: 2 * time.Minute}
}

func (*AnalyzePlanTool) Definitions() []ToolDefinition {
	return []ToolDefinition{{Name: "analyze_plan", Description: "识别拆分文档得到的某一页平面图：楼层名、主体区域和每个空间的名称、类别与位置框。传入的 reference 是拆分文档返回的页面图内部引用，page 是它的页码。名称以文字层为准；楼梯、电梯、设备和室外也会列出但随后由代码排除。结果写入任务进展，供后续出图和方案文本使用。", Parameters: json.RawMessage(analyzePlanParameters)}}
}

type analyzePlanInput struct {
	page      int
	reference model.AgentInternalObject
	layer     []analyzePlanTextSpan
}

type analyzePlanTextSpan struct {
	Text string  `json:"text"`
	CX   float64 `json:"cx"`
	CY   float64 `json:"cy"`
}

func (t *AnalyzePlanTool) parse(raw json.RawMessage) (analyzePlanInput, error) {
	var out analyzePlanInput
	obj, err := responsesJSONObject(raw, 16<<10)
	if err != nil || len(obj) != 3 {
		return out, ErrImageToolInvalid
	}
	page, ok := obj["page"].(json.Number)
	if !ok {
		return out, ErrImageToolInvalid
	}
	n, err := page.Int64()
	if err != nil || n < 1 || n > 500 {
		return out, ErrImageToolInvalid
	}
	out.page = int(n)
	ref, ok := obj["reference"].(map[string]any)
	if !ok || len(ref) != 4 {
		return out, ErrImageToolInvalid
	}
	key, ok1 := ref["object_key"].(string)
	size, ok2 := ref["size"].(json.Number)
	mime, ok3 := ref["mime_type"].(string)
	hash, ok4 := ref["sha256"].(string)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return out, ErrImageToolInvalid
	}
	bytes, err := size.Int64()
	if err != nil || bytes <= 0 {
		return out, ErrImageToolInvalid
	}
	out.reference = model.AgentInternalObject{ObjectKey: key, Size: bytes, MIMEType: mime, SHA256: hash}
	spans, ok := obj["text_layer"].([]any)
	if !ok || len(spans) > 512 {
		return out, ErrImageToolInvalid
	}
	for _, item := range spans {
		entry, ok := item.(map[string]any)
		if !ok || len(entry) != 3 {
			return out, ErrImageToolInvalid
		}
		text, ok1 := entry["text"].(string)
		cx, ok2 := entry["cx"].(json.Number)
		cy, ok3 := entry["cy"].(json.Number)
		if !ok1 || !ok2 || !ok3 || text == "" || len(text) > 128 {
			return out, ErrImageToolInvalid
		}
		x, errX := cx.Float64()
		y, errY := cy.Float64()
		if errX != nil || errY != nil || x < 0 || x > 100 || y < 0 || y > 100 {
			return out, ErrImageToolInvalid
		}
		out.layer = append(out.layer, analyzePlanTextSpan{Text: text, CX: x, CY: y})
	}
	return out, nil
}

// analyzePlanResult is the model's raw recognition output.
type analyzePlanResult struct {
	IsFloorPlan bool              `json:"is_floor_plan"`
	FloorName   string            `json:"floor_name"`
	TitleText   string            `json:"title_text"`
	PlanArea    analyzePlanBox    `json:"plan_area"`
	Spaces      []analyzePlanRoom `json:"spaces"`
}

type analyzePlanBox struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type analyzePlanRoom struct {
	Name     string         `json:"name"`
	Category string         `json:"category"`
	HasLabel bool           `json:"has_label"`
	BBox     analyzePlanBox `json:"bbox"`
}

// excludedCategories are listed by the model so it can name non-room regions,
// then dropped here: they must never become rooms in the plan or the document.
var excludedCategories = map[string]bool{
	"stairs": true, "elevator": true, "appliance": true, "outdoor": true,
	"balcony": true, "laundry": true, "storage": true, "other": true,
}

func analyzePlanClean(result analyzePlanResult) analyzePlanResult {
	cleaned := make([]analyzePlanRoom, 0, len(result.Spaces))
	for _, room := range result.Spaces {
		if excludedCategories[room.Category] {
			continue
		}
		if room.BBox.Width <= 0 || room.BBox.Height <= 0 || room.BBox.X < 0 || room.BBox.Y < 0 || room.BBox.X+room.BBox.Width > 100.5 || room.BBox.Y+room.BBox.Height > 100.5 {
			continue
		}
		room.Name = strings.TrimSpace(room.Name)
		cleaned = append(cleaned, room)
	}
	// Merge adjacent same-category rooms: the model tends to split a small
	// bathroom into two or three boxes (M0's known flaw).
	for i := 0; i < len(cleaned); i++ {
		for j := i + 1; j < len(cleaned); j++ {
			a, b := cleaned[i], cleaned[j]
			if a.Category != b.Category {
				continue
			}
			if boxesOverlap(a.BBox, b.BBox) {
				cleaned[i].BBox = unionBox(a.BBox, b.BBox)
				cleaned = append(cleaned[:j], cleaned[j+1:]...)
				j--
			}
		}
	}
	result.Spaces = cleaned
	return result
}

func boxesOverlap(a, b analyzePlanBox) bool {
	return a.X < b.X+b.Width && b.X < a.X+a.Width && a.Y < b.Y+b.Height && b.Y < a.Y+a.Height
}

func unionBox(a, b analyzePlanBox) analyzePlanBox {
	x0, y0 := min(a.X, b.X), min(a.Y, b.Y)
	x1, y1 := max(a.X+a.Width, b.X+b.Width), max(a.Y+a.Height, b.Y+b.Height)
	return analyzePlanBox{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}
}

func (t *AnalyzePlanTool) Advance(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
	if t == nil || ctx == nil || in.Model == nil || in.Tasks == nil {
		return ToolOutcome{}, ErrUnavailable
	}
	run := in.Claim.Run
	if run.UserID <= 0 || run.ConversationID <= 0 || in.Assets == nil {
		return ToolOutcome{}, ErrImageToolInvalid
	}
	input, err := t.parse(in.Call.Arguments)
	if err != nil {
		return analyzePlanFailure("image_arguments_invalid"), nil
	}
	// The reference must belong to this very run's conversation.
	data, err := in.Assets.GetOwned(ctx, run.UserID, run.ConversationID, input.reference)
	if err != nil {
		return analyzePlanFailure("image_arguments_invalid"), nil
	}
	// Build one model input: the page image plus the page's text-layer
	// coordinates, which M0 proved necessary to get room names right.
	image := json.RawMessage(`{"type":"input_image","detail":"auto","image_url":"data:` + input.reference.MIMEType + `;base64,` + base64.StdEncoding.EncodeToString(data) + `"}`)
	layerJSON, err := json.Marshal(input.layer)
	if err != nil {
		return ToolOutcome{}, err
	}
	layerText := analyzePlanInstructions + "\n文字层（文字与中心位置，占页面宽高的百分比，原点左上）：" + string(layerJSON)
	layer := json.RawMessage(`{"type":"input_text","text":` + mustJSONString(layerText) + `}`)
	answer, err := in.Model.JSON(ctx, ModelJSONCall{Purpose: "analyze_plan", SchemaName: analyzePlanSchemaName,
		Schema: json.RawMessage(analyzePlanSchema), Instructions: analyzePlanInstructions,
		UserContent: []json.RawMessage{layer, image}, MaxOutputTokens: 6144})
	if err != nil {
		if errors.Is(err, ErrModelCallLimit) {
			return analyzePlanFailure("model_call_limit"), nil
		}
		return ToolOutcome{}, err
	}
	var result analyzePlanResult
	if json.Unmarshal(answer, &result) != nil || !result.IsFloorPlan {
		return analyzePlanFailure("image_arguments_invalid"), nil
	}
	result = analyzePlanClean(result)
	// Persist the cleaned plan under the plan section, keeping earlier pages.
	state, err := in.Tasks.Update(ctx, in.TaskClaim, func(s *model.AgentTaskState) error {
		return mergePlanSection(s, input.page, result)
	})
	if err != nil {
		return ToolOutcome{}, err
	}
	out, err := json.Marshal(map[string]any{"page": input.page, "floor_name": result.FloorName, "title": result.TitleText,
		"room_count": len(result.Spaces), "version": state.Version})
	if err != nil {
		return ToolOutcome{}, err
	}
	return ToolOutcome{Status: "completed", Output: out}, nil
}

// mergePlanSection stores this page's result alongside any earlier pages.
func mergePlanSection(state *model.AgentTaskState, page int, result analyzePlanResult) error {
	plan := struct {
		Pages []json.RawMessage `json:"pages"`
	}{}
	if len(state.Plan) > 0 && json.Unmarshal(state.Plan, &plan) != nil {
		return ErrToolResultInvalid
	}
	encoded, err := json.Marshal(map[string]any{"page": page, "floor_name": result.FloorName,
		"title_text": result.TitleText, "plan_area": result.PlanArea, "spaces": result.Spaces})
	if err != nil {
		return err
	}
	replaced := false
	for i, raw := range plan.Pages {
		var existing struct {
			Page int `json:"page"`
		}
		if json.Unmarshal(raw, &existing) == nil && existing.Page == page {
			plan.Pages[i] = encoded
			replaced = true
			break
		}
	}
	if !replaced {
		plan.Pages = append(plan.Pages, encoded)
	}
	state.Plan, err = json.Marshal(plan)
	return err
}

// mustJSONString quotes a fixed instruction for embedding into a JSON raw
// message; the input is a compile-time constant, so encoding cannot fail.
func mustJSONString(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func analyzePlanFailure(code string) ToolOutcome {
	return ToolOutcome{Status: "failed", ErrorCode: code, ErrorMessage: runProcessorMessage(code)}
}
