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

const createStyleSchemaName = "style_card"

// createStyleSchema is M0-compatible strict JSON for a reusable style card.
const createStyleSchema = `{
  "type":"object",
  "properties":{
    "name":{"type":"string","maxLength":64},
    "palette":{"type":"array","maxItems":16,"items":{"type":"object","properties":{"name":{"type":"string","maxLength":32},"hex":{"type":"string","maxLength":16}},"required":["name","hex"],"additionalProperties":false}},
    "materials":{"type":"array","maxItems":32,"items":{"type":"string","maxLength":64}},
    "lighting":{"type":"string","maxLength":256},
    "furniture_language":{"type":"string","maxLength":256},
    "description":{"type":"string","maxLength":2048}
  },
  "required":["name","palette","materials","lighting","furniture_language","description"],
  "additionalProperties":false
}`

const createStyleParameters = `{
  "type":"object",
  "properties":{
    "style_name":{"type":"string","minLength":1,"maxLength":128},
    "reference_attachment_ids":{"type":"array","maxItems":5,"items":{"type":"string"}},
    "notes":{"type":["string","null"],"maxLength":2048}
  },
  "required":["style_name","reference_attachment_ids","notes"],
  "additionalProperties":false
}`

const createStyleInstructions = "你是建筑与室内设计风格助手。根据用户指定的风格、给出的参考图和补充要求，产出一份可复用的风格卡：配色（含色值）、主要材质、光线氛围、家具语言、一段描述。风格卡会被后续所有房间效果图共用，务必具体、可执行、彼此一致。不要臆造用户没要求的极值；名称沿用用户给的风格名。只输出严格 JSON。"

// CreateStyleTool turns a style name plus optional owned reference images into
// one style card and saves it to the conversation's style section.
type CreateStyleTool struct {
	// StyleRef resolves a reference image for this run's user. Injected to keep
	// the tool free of a direct database dependency.
	StyleRef func(context.Context, int64, string) (AttachmentInput, error)
}

func NewCreateStyleTool() *CreateStyleTool { return &CreateStyleTool{} }

func (*CreateStyleTool) Definitions() []ToolDefinition {
	return []ToolDefinition{{Name: "create_style", Description: "根据用户指定的风格、本次上传的参考图附件编号（可选）和补充要求，生成一份风格卡：配色（含色值）、材质、光线、家具语言与一段描述。结果写入任务进展，后续所有房间效果图共用同一份风格，保证风格统一。", Parameters: json.RawMessage(createStyleParameters)}}
}

// CreateStyleToolSpec bounds the style model call.
func CreateStyleToolSpec() ToolSpec {
	return ToolSpec{Label: "确定风格", Timeout: 2 * time.Minute}
}

type createStyleInput struct {
	name      string
	reference []string
	notes     string
}

func (t *CreateStyleTool) parse(raw json.RawMessage, allowed []string) (createStyleInput, error) {
	var out createStyleInput
	obj, err := responsesJSONObject(raw, 16<<10)
	if err != nil || len(obj) < 2 || len(obj) > 3 {
		return out, ErrImageToolInvalid
	}
	if _, ok := obj["style_name"]; !ok {
		return out, ErrImageToolInvalid
	}
	if _, ok := obj["reference_attachment_ids"]; !ok {
		return out, ErrImageToolInvalid
	}
	if len(obj) == 3 {
		if _, ok := obj["notes"]; !ok {
			return out, ErrImageToolInvalid
		}
	}
	name, ok := obj["style_name"].(string)
	if !ok || strings.TrimSpace(name) == "" || len(name) > 128 {
		return out, ErrImageToolInvalid
	}
	out.name = strings.TrimSpace(name)
	refs, ok := obj["reference_attachment_ids"].([]any)
	if !ok || len(refs) > 5 {
		return out, ErrImageToolInvalid
	}
	allowedMap := map[string]bool{}
	for _, id := range allowed {
		allowedMap[id] = true
	}
	seen := map[string]bool{}
	for _, item := range refs {
		id, ok := item.(string)
		if !ok || !runAttachmentID.MatchString(id) || !allowedMap[id] || seen[id] {
			return out, ErrImageToolInvalid
		}
		seen[id] = true
		out.reference = append(out.reference, id)
	}
	if rawNotes, exists := obj["notes"]; exists && rawNotes != nil {
		notes, ok := rawNotes.(string)
		if !ok || len(notes) > 2048 {
			return out, ErrImageToolInvalid
		}
		out.notes = notes
	}
	return out, nil
}

type styleCard struct {
	Name              string            `json:"name"`
	Palette           []json.RawMessage `json:"palette"`
	Materials         []json.RawMessage `json:"materials"`
	Lighting          string            `json:"lighting"`
	FurnitureLanguage string            `json:"furniture_language"`
	Description       string            `json:"description"`
}

func (t *CreateStyleTool) Advance(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
	if t == nil || ctx == nil || in.Model == nil || in.Tasks == nil || t.StyleRef == nil {
		return ToolOutcome{}, ErrUnavailable
	}
	run := in.Claim.Run
	if run.UserID <= 0 || run.ConversationID <= 0 {
		return ToolOutcome{}, ErrImageToolInvalid
	}
	allowed := in.AttachmentIDs
	if len(in.RequiredStyleRefs) > 0 {
		allowed = in.RequiredStyleRefs
	}
	input, err := t.parse(in.Call.Arguments, allowed)
	if err != nil {
		return createStyleFailure("image_arguments_invalid"), nil
	}
	if len(in.RequiredStyleRefs) > 0 {
		// A follow-up may have no new attachments. Re-read the frozen selection
		// through the same ownership and readiness checks, even if the model
		// omitted an ID from the tool arguments.
		input.reference = in.RequiredStyleRefs
	}
	// Build the model input: the user's notes plus any owned reference images.
	parts := []json.RawMessage{json.RawMessage(`{"type":"input_text","text":` + mustJSONString(createStyleInstructions+"\n风格："+input.name+"\n补充要求："+input.notes) + `}`)}
	for _, id := range input.reference {
		image, err := t.StyleRef(ctx, run.UserID, id)
		if err != nil || image.AttachmentID != id || image.FileKind != "image" || image.Status != "ready" || image.FileSize != int64(len(image.Data)) || len(image.Data) == 0 {
			return createStyleFailure("image_reference_unavailable"), nil
		}
		preview, mime, err := thumbnailImage(image.Data, image.MIMEType)
		if err != nil {
			preview, mime = image.Data, image.MIMEType
		}
		parts = append(parts, json.RawMessage(`{"type":"input_image","detail":"auto","image_url":"data:`+mime+`;base64,`+base64.StdEncoding.EncodeToString(preview)+`"}`))
	}
	answer, err := in.Model.JSON(ctx, ModelJSONCall{Purpose: "create_style", SchemaName: createStyleSchemaName,
		Schema: json.RawMessage(createStyleSchema), Instructions: createStyleInstructions,
		UserContent: parts, MaxOutputTokens: 2048})
	if err != nil {
		if errors.Is(err, ErrModelCallLimit) {
			return createStyleFailure("model_call_limit"), nil
		}
		return ToolOutcome{}, err
	}
	var card styleCard
	if !decodeDesignOutput(answer, createStyleSchema, &card) || strings.TrimSpace(card.Name) == "" {
		return createStyleFailure("image_arguments_invalid"), nil
	}
	// Keep the model's name but tie the card to the user's requested style.
	card.Name = input.name
	state, err := in.Tasks.Update(ctx, in.TaskClaim, func(s *model.AgentTaskState) error {
		encoded, err := json.Marshal(card)
		if err != nil {
			return err
		}
		s.Style = encoded
		return nil
	})
	if err != nil {
		return ToolOutcome{}, err
	}
	out, err := json.Marshal(map[string]any{"name": card.Name, "version": state.Version})
	if err != nil {
		return ToolOutcome{}, err
	}
	return ToolOutcome{Status: "completed", Output: out}, nil
}

func createStyleFailure(code string) ToolOutcome {
	return ToolOutcome{Status: "failed", ErrorCode: code, ErrorMessage: runProcessorMessage(code)}
}
