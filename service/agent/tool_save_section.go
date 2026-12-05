package agent

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"service/model"
)

const saveSectionParameters = `{
  "type":"object",
  "properties":{
    "kind":{"type":"string","enum":["design_note","concept","room_note","material_table","other"]},
    "title":{"type":"string","minLength":1,"maxLength":128},
    "content":{"type":"string","minLength":1,"maxLength":32768}
  },
  "required":["kind","title","content"],
  "additionalProperties":false
}`

// SaveSectionTool stores model-written text in the conversation's document
// section. The tool never writes prose itself: the model writes, the tool
// only persists, so the user can read the text in the reply even if the PDF
// cannot be opened.
type SaveSectionTool struct{}

func NewSaveSectionTool() *SaveSectionTool { return &SaveSectionTool{} }

func (*SaveSectionTool) Definitions() []ToolDefinition {
	return []ToolDefinition{{Name: "save_section", Description: "把模型写好的一段内容存进方案文档：设计说明、设计理念、房间说明、材料表或其他。同一 kind 再次保存会覆盖旧内容，其他章节保留。内容由你撰写，工具只负责保存；保存成功的结果也会出现在回复里，用户不必打开文档即可阅读。", Parameters: json.RawMessage(saveSectionParameters)}}
}

// SaveSectionToolSpec bounds the trivial persistence work.
func SaveSectionToolSpec() ToolSpec {
	return ToolSpec{Label: "保存章节", Timeout: 30 * time.Second}
}

// knownSectionKinds are the parts of a proposal document. A room note carries
// its room name in title; material_table holds a Markdown table in content.
var knownSectionKinds = map[string]bool{
	"design_note": true, "concept": true, "room_note": true, "material_table": true, "other": true,
}

type saveSectionInput struct {
	kind    string
	title   string
	content string
}

func (t *SaveSectionTool) parse(raw json.RawMessage) (saveSectionInput, error) {
	var out saveSectionInput
	obj, err := responsesJSONObject(raw, 64<<10)
	if err != nil || len(obj) != 3 {
		return out, ErrToolResultInvalid
	}
	for name := range obj {
		switch name {
		case "kind", "title", "content":
		default:
			return out, ErrToolResultInvalid
		}
	}
	kind, ok := obj["kind"].(string)
	if !ok || !knownSectionKinds[kind] {
		return out, ErrToolResultInvalid
	}
	title, ok := obj["title"].(string)
	if !ok || title == "" || len(title) > 128 || !utf8.ValidString(title) || strings.TrimSpace(title) != title {
		return out, ErrToolResultInvalid
	}
	content, ok := obj["content"].(string)
	if !ok || content == "" || len(content) > 32768 || !utf8.ValidString(content) || strings.IndexByte(content, 0) >= 0 {
		return out, ErrToolResultInvalid
	}
	out.kind, out.title, out.content = kind, title, content
	return out, nil
}

type savedSection struct {
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

func (t *SaveSectionTool) Advance(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
	if t == nil || ctx == nil || in.Tasks == nil {
		return ToolOutcome{}, ErrUnavailable
	}
	input, err := t.parse(in.Call.Arguments)
	if err != nil {
		return ToolOutcome{Status: "failed", ErrorCode: "tool_result_invalid", ErrorMessage: runProcessorMessage("tool_result_invalid")}, nil
	}
	state, err := in.Tasks.Update(ctx, in.TaskClaim, func(s *model.AgentTaskState) error {
		doc := struct {
			Sections []savedSection `json:"sections"`
		}{}
		if len(s.Document) > 0 && json.Unmarshal(s.Document, &doc) != nil {
			return ErrToolResultInvalid
		}
		section := savedSection{Kind: input.kind, Title: input.title, Content: input.content}
		replaced := false
		for i := range doc.Sections {
			if doc.Sections[i].Kind == input.kind {
				doc.Sections[i] = section
				replaced = true
				break
			}
		}
		if !replaced {
			doc.Sections = append(doc.Sections, section)
		}
		encoded, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		s.Document = encoded
		return nil
	})
	if err != nil {
		return ToolOutcome{}, err
	}
	out, err := json.Marshal(map[string]any{"kind": input.kind, "title": input.title, "chars": utf8.RuneCountInString(input.content), "version": state.Version})
	if err != nil {
		return ToolOutcome{}, err
	}
	return ToolOutcome{Status: "completed", Output: out}, nil
}
