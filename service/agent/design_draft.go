package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"service/model"
)

// A draft is an explicit request to publish a PDF from work already done.
// Mentioning a draft in an attachment, in history, or as a drawing style
// never grants this capability.
func requestsDesignDraft(prompt string) bool {
	clauses := strings.FieldsFunc(strings.ToLower(strings.TrimSpace(prompt)), func(r rune) bool { return strings.ContainsRune("，,。.;；!?！？\n", r) })
	requested := false
	for _, clause := range clauses {
		clause = strings.TrimSpace(clause)
		if clause == "算了" || clause == "不用了" || clause == "还是别做了" {
			requested = false
			continue
		}
		if !hasDraftWord(clause, "草稿", "初稿", "草案") {
			continue
		}
		if hasDraftWord(clause, "不要", "先别", "别出", "别做", "不出", "不做", "不生成", "不需要", "不想", "不用", "不必", "不是要", "是什么", "怎么", "如何", "解释", "如果", "假如", "举例", "提到", "示例", "草稿风格", "草稿纸", "铅笔草稿") {
			// A later retraction in the same message takes precedence.
			requested = false
			continue
		}
		document := hasDraftWord(clause, "方案", "文档", "册子", "pdf", "成册")
		// An unqualified “一份草稿” refers to the active booklet. A sketch
		// explicitly named as an image belongs to the normal image workflow.
		bare := strings.NewReplacer("初稿", "草稿", "草案", "草稿").Replace(clause)
		short := hasDraftWord(bare, "出草稿", "做草稿", "看草稿", "要草稿", "一份草稿", "一版草稿", "个草稿", "给我草稿")
		if (short || document) && hasDraftWord(clause, "给我", "想要", "我要", "先出", "先看", "先做", "做个", "做一", "做份", "做方案", "生成", "出份", "出个", "出一", "导出", "汇编", "整理", "制作", "发我", "来一", "发一") {
			requested = true
		}
	}
	return requested
}

func hasDraftWord(s string, words ...string) bool {
	for _, word := range words {
		if strings.Contains(s, word) {
			return true
		}
	}
	return false
}

func canBuildDraft(s *RunExecutionContext) bool {
	for _, tool := range s.Tools {
		if tool.Name == "build_document" {
			return s.Selection.Supports("function_call")
		}
	}
	return false
}

func draftDocumentTitle(title string) string {
	return markedDocumentTitle(title, "（草稿）")
}

func markedDocumentTitle(title, suffix string) string {
	title = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(title), suffix))
	if title == "" {
		title = "设计方案册"
	}
	for len(title)+len(suffix) > 128 {
		_, n := utf8.DecodeLastRuneInString(title)
		title = title[:len(title)-n]
	}
	return title + suffix
}

// The draft gets its own snapshot. A registered image is always included and
// must pass the same byte/ownership checks as a finished proposal.
func draftDocumentState(state *model.AgentTaskState, version int64) (*model.AgentTaskState, int, error) {
	g, err := loadDesignGoal(state)
	if err != nil {
		return nil, 0, err
	}
	if version <= 0 || g.Version != version || g.Intent.Workflow != "design_document" {
		return nil, 0, ErrToolResultInvalid
	}
	sections, missing, err := designSections(state, &g)
	if err != nil {
		return nil, 0, err
	}
	var images []documentPlanImage
	var missingImages []string
	for _, t := range g.Items {
		if t.ArtifactID == "" {
			missingImages = append(missingImages, t.ID+" "+t.Label)
			continue
		}
		if !runArtifactID.MatchString(t.ArtifactID) {
			return nil, 0, ErrToolResultInvalid
		}
		images = append(images, documentPlanImage{ArtifactID: t.ArtifactID, Purpose: t.Kind, StepName: t.Label,
			TargetID: t.ID, PageKey: t.pageKey(), Source: t.Source, Page: t.Page, RoomBox: validProposalRoomBox(t.RoomBox)})
	}
	lines := []string{fmt.Sprintf("已收录 %d 张图、%d 个章节。", len(images), len(sections))}
	if len(g.Items) == 0 {
		lines = append(lines, "待补图片：楼层和房间清单仍待核对，最终图片数量尚未确定。")
	} else if len(missingImages) > 0 {
		lines = append(lines, fmt.Sprintf("待补图片（%d 张）", len(missingImages)))
		lines = append(lines, missingImages...)
	} else {
		lines = append(lines, "清单内的图片已齐。")
	}
	if len(missing) > 0 {
		lines = append(lines, fmt.Sprintf("待补章节（%d 项）", len(missing)))
		lines = append(lines, missing...)
	} else {
		lines = append(lines, "清单内的章节已齐。")
	}
	content := strings.Join(lines, "\n")
	if len(sections) < 40 {
		sections = append([]savedSection{{Kind: "other", Title: "草稿交付清单", Content: content}}, sections...)
	} else {
		// At the renderer's section limit, attach the inventory to an
		// existing text paragraph; leave material table syntax intact.
		added := false
		for i, s := range sections {
			if s.Kind != "material_table" && len(s.Content)+len(content)+2 <= 32768 {
				sections[i].Content = content + "\n\n" + s.Content
				added = true
				break
			}
		}
		if !added {
			return nil, 0, ErrToolResultInvalid
		}
	}
	result := *state
	result.Plan, err = json.Marshal(map[string]any{"images": images})
	if err != nil {
		return nil, 0, err
	}
	result.Document, err = json.Marshal(map[string]any{"sections": sections})
	return &result, len(images), err
}

func appendDraftMissingPlans(state *model.AgentTaskState, pageKeys []string) error {
	if state == nil || len(pageKeys) == 0 {
		return nil
	}
	var doc struct {
		Sections []savedSection `json:"sections"`
	}
	if err := json.Unmarshal(state.Document, &doc); err != nil {
		return err
	}
	note := "待补对应平面：" + strings.Join(pageKeys, "、") + "。当前草稿保留已完成效果图。"
	for i := range doc.Sections {
		if doc.Sections[i].Kind == "other" && doc.Sections[i].Title == "草稿交付清单" {
			doc.Sections[i].Content += "\n" + note
			var err error
			state.Document, err = json.Marshal(doc)
			return err
		}
	}
	if len(doc.Sections) >= 40 {
		return ErrToolResultInvalid
	}
	doc.Sections = append([]savedSection{{Kind: "other", Title: "草稿交付清单", Content: note}}, doc.Sections...)
	var err error
	state.Document, err = json.Marshal(doc)
	return err
}

func draftStatus(g *designGoal, document string) string {
	if document == "" {
		return "本轮未生成方案册草稿。请检查已生成图片的可用性，随后重试。"
	}
	text := "已生成方案册草稿，可在本轮 PDF 卡片打开。草稿列出了已收录成果和待补项目。"
	switch {
	case g.Quote.Code != "" && g.Quote.ApprovedRun == 0:
		text += "\n正式方案仍按原报价执行。需要出图时请回复「确认报价 " + g.Quote.Code + "」。"
	case g.Quote.ApprovedRun != 0 && !g.imagesReady():
		text += "\n需要继续正式出图时请回复「继续出图」。"
	}
	return text
}
