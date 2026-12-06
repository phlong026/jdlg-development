package agent

import (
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
}

const imageToolParameters = `{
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
    "user_instructions":{"type":"string","minLength":1,"maxLength":4096}
  },
  "required":["design_brief","reference_attachment_ids","source_artifact_id","generation_mode","aspect_ratio","generate_count","user_instructions"],
  "additionalProperties":false
}`

func ImageToolDefinition() ToolDefinition {
	return ToolDefinition{Name: "generate_image", Description: "根据已理解的设计资料生成建筑或空间效果图。只在用户要求生成或修改图片时使用；未指定数量时生成1张，每个任务累计最多3张。参考图只能从本次输入提供的图片附件ID目录中选择；继续修改必须保留用户选定的来源成果ID。PDF内容应整理进设计需求，不作为参考图片。不得提交网络URL、存储路径、用户ID、价格或供应商参数。只有工具返回完成成果后才能声称图片已经生成。", Parameters: json.RawMessage(imageToolParameters)}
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
	var out ImageToolArguments
	obj, err := responsesJSONObject(raw, 16<<10)
	if err != nil || len(obj) != 7 {
		return out, ErrImageToolInvalid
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
	imageCount := len(out.ReferenceAttachmentIDs)
	if out.SourceArtifactID != "" {
		imageCount++
	}
	if imageCount > 5 || (out.GenerationMode == "text_to_image" && imageCount != 0) || (out.GenerationMode == "image_to_image" && imageCount == 0) || (out.GenerationMode != "text_to_image" && out.GenerationMode != "image_to_image") {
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
	return out, nil
}

func (a ImageToolArguments) digest() string {
	data, _ := json.Marshal(a)
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func (a ImageToolArguments) matchesFrozenTarget(record *model.AgentIntentRecord, allowed []string) bool {
	if record == nil || model.ValidateAgentIntentRecord(*record) != nil || record.Decision != "execute" || record.Plan.ExpectedCount == nil {
		return false
	}
	plan := record.Plan
	if a.GenerateCount < 1 || a.GenerateCount > *plan.ExpectedCount || a.DesignBrief.PreserveStructure != plan.PreserveStructure || a.SourceArtifactID != plan.SourceArtifactID {
		return false
	}
	return orderedSubset(a.ReferenceAttachmentIDs, allowed)
}

func frozenReferenceSubset(record *model.AgentIntentRecord, allowed []string) []string {
	if record == nil || record.Decision != "execute" || record.Plan.ExpectedCount == nil {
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
