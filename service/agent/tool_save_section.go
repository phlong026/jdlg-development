package agent

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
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
// section. The reply and the booklet use the same saved copy, without
// file and page annotations from the input documents.
type SaveSectionTool struct{}

var errSaveSectionDocumentTooLarge = errors.New("saved document exceeds task section limit")

func NewSaveSectionTool() *SaveSectionTool { return &SaveSectionTool{} }

func (*SaveSectionTool) Definitions() []ToolDefinition {
	return []ToolDefinition{{Name: "save_section", Description: "把模型写好的一段内容存进方案文档：设计说明、设计理念、房间说明、材料表或其他。同一房间的说明按稳定交付项编号更新，标题写为「编号 楼层·房间」；其他类别按 kind 更新。内容由你撰写，工具只负责保存；保存成功的结果也会出现在回复里，用户不必打开文档即可阅读。", Parameters: json.RawMessage(saveSectionParameters)}}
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
	kind     string
	title    string
	targetID string
	content  string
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
	if out.kind == "room_note" {
		out.targetID = roomTargetID(title)
	}
	return out, nil
}

type savedSection struct {
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Content  string `json:"content"`
	TargetID string `json:"target_id,omitempty"`
}

var roomTargetTitle = regexp.MustCompile(`^(D[0-9]+P[0-9]+R[0-9]+)\s+`)

func roomTargetID(title string) string {
	if id, _, ok := strings.Cut(title, " "); ok && strings.Contains(id, "V") && deliveryID(id) {
		return id
	}
	match := roomTargetTitle.FindStringSubmatch(title)
	if len(match) == 2 {
		return match[1]
	}
	return ""
}

func (t *SaveSectionTool) Advance(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
	if t == nil || ctx == nil || in.Tasks == nil {
		return ToolOutcome{}, ErrUnavailable
	}
	input, err := t.parse(in.Call.Arguments)
	if err != nil {
		return ToolOutcome{Status: "failed", ErrorCode: "tool_result_invalid", ErrorMessage: runProcessorMessage("tool_result_invalid")}, nil
	}
	input.content = bookletProse(input.kind, input.content)
	if strings.TrimSpace(input.content) == "" {
		return ToolOutcome{Status: "failed", ErrorCode: "section_text_missing", ErrorMessage: runProcessorMessage("section_text_missing")}, nil
	}
	state, err := in.Tasks.Update(ctx, in.TaskClaim, func(s *model.AgentTaskState) error {
		doc := struct {
			Sections []savedSection `json:"sections"`
		}{}
		if len(s.Document) > 0 && json.Unmarshal(s.Document, &doc) != nil {
			return ErrToolResultInvalid
		}
		section := savedSection{Kind: input.kind, Title: input.title, TargetID: input.targetID, Content: input.content}
		replaced := false
		for i := range doc.Sections {
			// Room notes are keyed by their room title. A conversation may save
			// one note per room across many runs, so replacing by kind alone would
			// silently discard every earlier room.
			if doc.Sections[i].Kind == input.kind &&
				(input.kind != "room_note" || (input.targetID != "" && doc.Sections[i].TargetID == input.targetID) || (input.targetID == "" && doc.Sections[i].TargetID == "" && doc.Sections[i].Title == input.title)) {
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
		// AgentTaskModel rejects overlong sections after this callback. Reject
		// here instead, so the model gets a correctable tool result rather than a
		// transport-style task-state retry.
		if len(encoded) > model.AgentTaskSectionMaxBytes {
			return errSaveSectionDocumentTooLarge
		}
		s.Document = encoded
		return nil
	})
	if errors.Is(err, errSaveSectionDocumentTooLarge) {
		return ToolOutcome{Status: "failed", ErrorCode: "section_too_large", ErrorMessage: "方案章节超出可保存范围，请缩短说明或材料表后重试"}, nil
	}
	if err != nil {
		return ToolOutcome{}, err
	}
	out, err := json.Marshal(map[string]any{"kind": input.kind, "title": input.title, "chars": utf8.RuneCountInString(input.content), "version": state.Version})
	if err != nil {
		return ToolOutcome{}, err
	}
	return ToolOutcome{Status: "completed", Output: out}, nil
}
