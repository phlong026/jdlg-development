package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"service/model"
)

var ErrImageToolInvalid = errors.New("invalid image generation request")

type ImageDesignBrief struct {
	BuildingType      string `json:"building_type"`
	Floors            *int64 `json:"floors"`
	Style             string `json:"style"`
	ExteriorMaterial  string `json:"exterior_material"`
	Roof              string `json:"roof"`
	PreserveStructure bool   `json:"preserve_structure"`
}

type ImageToolArguments struct {
	DesignBrief            ImageDesignBrief `json:"design_brief"`
	ReferenceAttachmentIDs []string         `json:"reference_attachment_ids"`
	SourceArtifactID       string           `json:"source_artifact_id"`
	GenerationMode         string           `json:"generation_mode"`
	AspectRatio            string           `json:"aspect_ratio"`
	GenerateCount          int64            `json:"generate_count"`
	UserInstructions       string           `json:"user_instructions"`
	// Multi-step additions. Optional: a run with only the shipped fields parses
	// exactly as before. InternalReferences are stored files this run produced
	// (a rendered page, a crop); they are in digest() so a replay can never
	// reuse a paid child for a different reference.
	Purpose            string                      `json:"purpose,omitempty"`
	StepName           string                      `json:"step_name,omitempty"`
	InternalReferences []model.AgentInternalObject `json:"internal_references,omitempty"`
}

const imageToolBaseParameters = `{
  "type":"object",
  "properties":{
    "design_brief":{
      "type":"object",
      "properties":{
        "building_type":{"type":"string","enum":["villa","residential","commercial","interior","urban","other"]},
        "floors":{"type":["integer","null"],"minimum":1,"maximum":99},
        "style":{"type":"string","maxLength":128},
        "exterior_material":{"type":"string","maxLength":256},
        "roof":{"type":"string","maxLength":256},
        "preserve_structure":{"type":"boolean"}
      },
      "required":["building_type","floors","style","exterior_material","roof","preserve_structure"],
      "additionalProperties":false
    },
    "reference_attachment_ids":{"type":"array","items":{"type":"string"},"maxItems":5},
    "source_artifact_id":{"type":["string","null"]},
    "generation_mode":{"type":"string","enum":["text_to_image","image_to_image"]},
    "aspect_ratio":{"type":"string","enum":["1:1","16:9","9:16","4:3","3:4","21:9","3:2","2:3","5:4","4:5"]},
    "generate_count":{"type":"integer","minimum":1,"maximum":3},
    "user_instructions":{"type":"string","minLength":1,"maxLength":4096}`

// Only existing checkpoints may use this original seven-field contract.
const originalImageToolParameters = imageToolBaseParameters + `
  },
  "required":["design_brief","reference_attachment_ids","source_artifact_id","generation_mode","aspect_ratio","generate_count","user_instructions"],
  "additionalProperties":false
}`

const imageToolParameters = imageToolBaseParameters + `,
    "purpose":{"type":["string","null"],"enum":["color_plan","room_render","free",null]},
    "step_name":{"type":["string","null"],"maxLength":16},
    "internal_references":{"type":["array","null"],"maxItems":5,"items":{"type":"object","properties":{
      "object_key":{"type":"string"},"size":{"type":"integer"},"mime_type":{"type":"string"},"sha256":{"type":"string"}
    },"required":["object_key","size","mime_type","sha256"],"additionalProperties":false}}
  },
  "required":["design_brief","reference_attachment_ids","source_artifact_id","generation_mode","aspect_ratio","generate_count","user_instructions","purpose","step_name","internal_references"],
  "additionalProperties":false
}`

// Keep the frozen tool schema compatible with existing runs. Only the
// instructions and prompt for an explicitly general image change.
const generalImageDescription = "仅在用户明确要求生成或修改图片时使用。把画面内容、文案和排版写入 user_instructions。design_brief 中 building_type 填 other，floors 填 null，exterior_material 和 roof 填空字符串，style 填画面风格或空字符串，preserve_structure 与任务目标一致。purpose 填 free，step_name 填 5 个汉字以内的图片标题或 null，internal_references 填 null。reference_attachment_ids 仅用本次指定的图片附件编号，无则填 []；source_artifact_id 仅用用户明确选定的原图编号，无则填 null。有参考图或原图时 generation_mode 用 image_to_image，否则用 text_to_image。按要求填写 aspect_ratio 和 generate_count，默认 1 张，每轮最多 3 张。不得提交网络地址、存储路径、用户编号、价格或供应商参数。只有工具返回成果后才能声称已生成。"

func isGeneralImagePlan(record *model.AgentIntentRecord) bool {
	return record != nil && record.Plan.Domain == "general" && record.Plan.Workflow == "image"
}

func ImageToolDefinition() ToolDefinition {
	return ToolDefinition{Name: "generate_image", Description: "根据已理解的设计资料生成建筑或空间效果图。只在用户要求生成或修改图片时使用；未指定数量时生成1张，每个任务累计最多3张。参考图只能从本次输入提供的图片附件ID目录中选择；继续修改必须保留用户选定的来源成果ID。多步任务可选传 purpose（color_plan/room_render/free）、step_name（这一步的中文名，显示在进度里）和 internal_references（拆分文档等工具产出的内部图片引用）；内部引用只能来自本会话。PDF内容应整理进设计需求，不作为参考图片。不得提交网络URL、存储路径、用户ID、价格或供应商参数。只有工具返回完成成果后才能声称图片已经生成。", Parameters: json.RawMessage(imageToolParameters)}
}

func imageToolText(value any, maxBytes int, allowEmpty bool) (string, bool) {
	s, ok := value.(string)
	s = strings.TrimSpace(s)
	if !ok || len(s) > maxBytes || (!allowEmpty && s == "") || !utf8.ValidString(s) {
		return "", false
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return "", false
		}
	}
	return s, true
}

func parseImageToolArguments(raw json.RawMessage, invocation ToolInvocation) (ImageToolArguments, error) {
	return parseImageToolArgumentsContext(context.Background(), raw, invocation)
}

// parseImageToolArgumentsContext keeps the first real execution cancellable.
// Checkpoint validation and an already-created child deliberately skip the
// mutable object read; a replay must remain recoverable after source cleanup.
func parseImageToolArgumentsContext(ctx context.Context, raw json.RawMessage, invocation ToolInvocation) (ImageToolArguments, error) {
	var out ImageToolArguments
	obj, err := responsesJSONObject(raw, 16<<10)
	if err != nil || len(obj) < 7 || len(obj) > 10 {
		return out, ErrImageToolInvalid
	}
	// Only the shipped fields plus the three optional additions are known.
	for name := range obj {
		switch name {
		case "design_brief", "reference_attachment_ids", "source_artifact_id", "generation_mode", "aspect_ratio", "generate_count", "user_instructions", "purpose", "step_name", "internal_references":
		default:
			return out, ErrImageToolInvalid
		}
	}
	brief, ok := obj["design_brief"].(map[string]any)
	if !ok || len(brief) != 6 {
		return out, ErrImageToolInvalid
	}
	if out.DesignBrief.BuildingType, ok = imageToolText(brief["building_type"], 32, false); !ok {
		return out, ErrImageToolInvalid
	}
	switch out.DesignBrief.BuildingType {
	case "villa", "residential", "commercial", "interior", "urban", "other":
	default:
		return out, ErrImageToolInvalid
	}
	floors, exists := brief["floors"]
	if !exists {
		return out, ErrImageToolInvalid
	}
	if floors != nil {
		n, ok := floors.(json.Number)
		if !ok {
			return out, ErrImageToolInvalid
		}
		value, err := n.Int64()
		if err != nil || value < 1 || value > 99 {
			return out, ErrImageToolInvalid
		}
		out.DesignBrief.Floors = &value
	}
	if out.DesignBrief.Style, ok = imageToolText(brief["style"], 512, true); !ok || utf8.RuneCountInString(out.DesignBrief.Style) > 128 {
		return out, ErrImageToolInvalid
	}
	if out.DesignBrief.ExteriorMaterial, ok = imageToolText(brief["exterior_material"], 1024, true); !ok || utf8.RuneCountInString(out.DesignBrief.ExteriorMaterial) > 256 {
		return out, ErrImageToolInvalid
	}
	if out.DesignBrief.Roof, ok = imageToolText(brief["roof"], 1024, true); !ok || utf8.RuneCountInString(out.DesignBrief.Roof) > 256 {
		return out, ErrImageToolInvalid
	}
	if out.DesignBrief.PreserveStructure, ok = brief["preserve_structure"].(bool); !ok {
		return out, ErrImageToolInvalid
	}
	values, ok := obj["reference_attachment_ids"].([]any)
	if !ok || len(values) > 5 {
		return out, ErrImageToolInvalid
	}
	allowed := make(map[string]bool, len(invocation.AttachmentIDs))
	for _, id := range invocation.AttachmentIDs {
		allowed[id] = true
	}
	seen := map[string]bool{}
	out.ReferenceAttachmentIDs = []string{}
	for _, value := range values {
		id, ok := value.(string)
		if !ok || !runAttachmentID.MatchString(id) || !allowed[id] || seen[id] {
			return out, ErrImageToolInvalid
		}
		seen[id] = true
		out.ReferenceAttachmentIDs = append(out.ReferenceAttachmentIDs, id)
	}
	source, exists := obj["source_artifact_id"]
	if !exists {
		return out, ErrImageToolInvalid
	}
	if source != nil {
		var ok bool
		out.SourceArtifactID, ok = source.(string)
		if !ok || (out.SourceArtifactID != "" && !runArtifactID.MatchString(out.SourceArtifactID)) {
			return out, ErrImageToolInvalid
		}
	}
	if out.SourceArtifactID != invocation.SourceArtifactID {
		return out, ErrImageToolInvalid
	}
	if out.GenerationMode, ok = imageToolText(obj["generation_mode"], 20, false); !ok {
		return out, ErrImageToolInvalid
	}
	if out.GenerationMode != "text_to_image" && out.GenerationMode != "image_to_image" {
		return out, ErrImageToolInvalid
	}
	if out.AspectRatio, ok = imageToolText(obj["aspect_ratio"], 8, false); !ok {
		return out, ErrImageToolInvalid
	}
	switch out.AspectRatio {
	case "1:1", "16:9", "9:16", "4:3", "3:4", "21:9", "3:2", "2:3", "5:4", "4:5":
	default:
		return out, ErrImageToolInvalid
	}
	n, ok := obj["generate_count"].(json.Number)
	if !ok {
		return out, ErrImageToolInvalid
	}
	out.GenerateCount, err = n.Int64()
	if err != nil || out.GenerateCount < 1 || out.GenerateCount > 3 {
		return out, ErrImageToolInvalid
	}
	if out.UserInstructions, ok = imageToolText(obj["user_instructions"], 16<<10, false); !ok || utf8.RuneCountInString(out.UserInstructions) > 4096 {
		return out, ErrImageToolInvalid
	}
	// Optional multi-step fields. Missing values keep the shipped behaviour;
	// supplied values are validated here, never trusted from the model.
	if value, exists := obj["purpose"]; exists && value != nil {
		purpose, ok := value.(string)
		if !ok || (purpose != "color_plan" && purpose != "room_render" && purpose != "free") {
			return out, ErrImageToolInvalid
		}
		out.Purpose = purpose
	}
	if value, exists := obj["step_name"]; exists && value != nil {
		name, ok := value.(string)
		if !ok || name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 16 || !validStepName(name) {
			return out, ErrImageToolInvalid
		}
		out.StepName = name
	}
	if value, exists := obj["internal_references"]; exists && value != nil {
		refs, ok := value.([]any)
		if !ok || len(refs) > 5 || len(refs) > 0 && isGeneralImagePlan(invocation.FrozenTarget) {
			return out, ErrImageToolInvalid
		}
		for _, item := range refs {
			entry, ok := item.(map[string]any)
			if !ok || len(entry) != 4 {
				return out, ErrImageToolInvalid
			}
			key, ok1 := entry["object_key"].(string)
			size, ok2 := entry["size"].(json.Number)
			mime, ok3 := entry["mime_type"].(string)
			hash, ok4 := entry["sha256"].(string)
			if !ok1 || !ok2 || !ok3 || !ok4 {
				return out, ErrImageToolInvalid
			}
			bytes, err := size.Int64()
			if err != nil || bytes <= 0 {
				return out, ErrImageToolInvalid
			}
			ref := model.AgentInternalObject{ObjectKey: key, Size: bytes, MIMEType: mime, SHA256: hash}
			// Only files this very run stored for its conversation may be used.
			if model.ValidateAgentInternalObject(ref, invocation.Claim.Run.UserID, invocation.Claim.Run.ConversationID) != nil {
				return out, ErrImageToolInvalid
			}
			if !invocation.SkipInternalReferenceLookup {
				if invocation.Assets == nil {
					return out, ErrImageToolInvalid
				}
				if err := ctx.Err(); err != nil {
					return out, err
				}
				if _, err := invocation.Assets.GetOwned(ctx, invocation.Claim.Run.UserID, invocation.Claim.Run.ConversationID, ref); err != nil {
					return out, ErrImageToolInvalid
				}
			}
			out.InternalReferences = append(out.InternalReferences, ref)
		}
	}
	// Reference count is checked after internal references are parsed: a
	// colour-plan底图 arrives as an internal reference in image_to_image mode.
	imageCount := len(out.ReferenceAttachmentIDs) + len(out.InternalReferences)
	if out.SourceArtifactID != "" {
		imageCount++
	}
	if imageCount > 5 || (out.GenerationMode == "text_to_image" && imageCount != 0) || (out.GenerationMode == "image_to_image" && imageCount == 0) {
		return out, ErrImageToolInvalid
	}
	return out, nil
}

// validStepName keeps a progress label readable and safe to show in the UI.
func validStepName(name string) bool {
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return strings.TrimSpace(name) == name
}

func (a ImageToolArguments) digest() string {
	data, _ := json.Marshal(a)
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func (a ImageToolArguments) matchesFrozenTarget(record *model.AgentIntentRecord, allowed []string) bool {
	if record == nil || model.ValidateAgentIntentRecord(*record) != nil || record.Decision != "execute" {
		return false
	}
	plan := record.Plan
	if isGeneralImagePlan(record) && (len(a.InternalReferences) != 0 || a.Purpose != "" && a.Purpose != "free") {
		return false
	}
	// Legacy image executions pin the count to the approved ExpectedCount.
	// Extended multi-tool executions may leave it unset; their image calls
	// keep the per-turn three-image ceiling instead.
	maxCount := int64(3)
	if plan.ExpectedCount != nil {
		maxCount = *plan.ExpectedCount
	}
	if a.GenerateCount < 1 || a.GenerateCount > maxCount || a.DesignBrief.PreserveStructure != plan.PreserveStructure || a.SourceArtifactID != plan.SourceArtifactID {
		return false
	}
	return orderedSubset(a.ReferenceAttachmentIDs, allowed)
}

func frozenReferenceSubset(record *model.AgentIntentRecord, allowed []string) []string {
	if record == nil || record.Decision != "execute" {
		return nil
	}
	subset := make([]string, 0, len(record.Plan.AttachmentIDs))
	for _, id := range record.Plan.AttachmentIDs {
		for _, allowedID := range allowed {
			if id == allowedID {
				subset = append(subset, id)
				break
			}
		}
	}
	return subset
}

func orderedSubset(values, allowed []string) bool {
	if len(values) > len(allowed) {
		return false
	}
	index := 0
	for _, value := range values {
		for index < len(allowed) && allowed[index] != value {
			index++
		}
		if index == len(allowed) {
			return false
		}
		index++
	}
	return true
}

func (a ImageToolArguments) generalPrompt() string {
	parts := []string{a.UserInstructions}
	if a.DesignBrief.Style != "" {
		parts = append(parts, "画面风格："+a.DesignBrief.Style)
	}
	if a.GenerationMode == "image_to_image" && a.DesignBrief.PreserveStructure {
		parts = append(parts, "保留原图的主体与构图，只调整用户指定的内容。")
	}
	parts = append(parts, "画面比例："+a.AspectRatio)
	return strings.Join(parts, "\n")
}

func (a ImageToolArguments) prompt() string {
	labels := map[string]string{"villa": "别墅", "residential": "住宅", "commercial": "商业建筑", "interior": "室内空间", "urban": "城市更新", "other": "建筑或空间设计"}
	parts := []string{"请根据以下已整理的设计需求生成效果图。", "设计类型：" + labels[a.DesignBrief.BuildingType]}
	if a.DesignBrief.Floors != nil {
		parts = append(parts, fmt.Sprintf("层数：%d", *a.DesignBrief.Floors))
	}
	for _, item := range [][2]string{{"设计风格", a.DesignBrief.Style}, {"外立面材料", a.DesignBrief.ExteriorMaterial}, {"屋顶要求", a.DesignBrief.Roof}} {
		if item[1] != "" {
			parts = append(parts, item[0]+"："+item[1])
		}
	}
	if a.DesignBrief.PreserveStructure {
		parts = append(parts, "保留参考图或来源成果的主体结构、空间关系与开窗位置，按照用户要求调整设计。")
	}
	parts = append(parts, "用户要求："+a.UserInstructions, "画面比例："+a.AspectRatio)
	return strings.Join(parts, "\n")
}

// promptWithStyle keeps the persisted style card in every drawing prompt;
// later model turns need not reconstruct it from compressed conversation text.
func (a ImageToolArguments) promptWithStyle(raw json.RawMessage) string {
	prompt := a.prompt()
	if len(raw) == 0 {
		return prompt
	}
	var card struct {
		Name    string `json:"name"`
		Palette []struct {
			Name string `json:"name"`
			Hex  string `json:"hex"`
		} `json:"palette"`
		Materials         []string `json:"materials"`
		Lighting          string   `json:"lighting"`
		FurnitureLanguage string   `json:"furniture_language"`
		Description       string   `json:"description"`
	}
	if json.Unmarshal(raw, &card) != nil {
		return prompt
	}
	parts := make([]string, 0, 5)
	if value, ok := imageToolText(card.Name, 256, true); ok && value != "" {
		parts = append(parts, "风格卡名称："+value)
	}
	if len(card.Palette) > 0 && len(card.Palette) <= 16 {
		palette := make([]string, 0, len(card.Palette))
		for _, item := range card.Palette {
			name, nameOK := imageToolText(item.Name, 128, false)
			hex, hexOK := imageToolText(item.Hex, 64, false)
			if nameOK && hexOK {
				palette = append(palette, name+" "+hex)
			}
		}
		if len(palette) > 0 {
			parts = append(parts, "风格卡配色："+strings.Join(palette, "、"))
		}
	}
	if len(card.Materials) > 0 && len(card.Materials) <= 32 {
		materials := make([]string, 0, len(card.Materials))
		for _, item := range card.Materials {
			if value, ok := imageToolText(item, 256, false); ok {
				materials = append(materials, value)
			}
		}
		if len(materials) > 0 {
			parts = append(parts, "风格卡材质："+strings.Join(materials, "、"))
		}
	}
	for _, item := range [][2]string{{"风格卡光线", card.Lighting}, {"风格卡家具语言", card.FurnitureLanguage}, {"风格卡说明", card.Description}} {
		if value, ok := imageToolText(item[1], 4096, true); ok && value != "" {
			parts = append(parts, item[0]+"："+value)
		}
	}
	if len(parts) == 0 {
		return prompt
	}
	return prompt + "\n" + strings.Join(parts, "\n")
}
