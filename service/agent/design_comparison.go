package agent

import (
	"strings"

	"service/model"
)

const maxComparisonFloors = 60 // two assets per floor, 120 per booklet

// A comparison uses the existing color-plan targets. The original page is
// already owned by this conversation and must never be quoted as a new image.
func floorComparison(p model.AgentIntentPlan) bool {
	return p.Workflow == "floorplan_color" && p.ExpectedOutput == "pdf"
}

func designPDF(p model.AgentIntentPlan) bool {
	return p.Workflow == "design_document" || floorComparison(p)
}

// Older planners classify every architectural PDF as a full proposal. Narrow
// an explicit plan-to-plan comparison only when no room or text was requested.
func planComparisonOnly(prompt string) bool {
	has := func(words ...string) bool {
		for _, word := range words {
			if strings.Contains(prompt, word) {
				return true
			}
		}
		return false
	}
	return has("对照", "对比", "前后比较") && has("平面图", "户型图", "原图") && has("彩平", "渲染", "上色") &&
		!has("房间", "各空间", "每个空间", "每个区域", "室内效果图", "空间效果图", "材料", "设计说明", "设计理念", "完整方案册", "完整设计方案")
}

func (s *RunExecutionContext) designStyleReferences(p model.AgentIntentPlan) []string {
	if !strings.Contains(s.Prompt, "参考图") && !strings.Contains(s.Prompt, "参考上传") && !strings.Contains(s.Prompt, "参照上传") {
		return nil
	}
	if len(refsForGoal(s.Attachments, p.AttachmentIDs)) == 0 {
		return nil
	}
	var ids []string
	for _, a := range s.Attachments {
		if a.Kind == "image" && containsDesignID(p.AttachmentIDs, a.ID) {
			ids = append(ids, a.ID)
		}
	}
	return ids
}

func (s *RunExecutionContext) normalizeDesignPDF(p model.AgentIntentPlan) model.AgentIntentPlan {
	if !s.DesignPolicy || s.DesignDraft || s.DesignVersion != 0 || p.Domain == "general" || p.Action != "generate" || p.ExpectedOutput != "pdf" || !designPDF(p) {
		return p
	}
	if p.Workflow == "design_document" && planComparisonOnly(s.Prompt) {
		p.Workflow = "floorplan_color"
	}
	if floorComparison(p) {
		p.PreserveStructure = true
	}
	if len(s.designStyleReferences(p)) > 0 {
		p.ReuseStyle = false
		if p.Style == "" {
			p.Style = "按参考图提取配色与材质"
		}
	}
	return p
}
