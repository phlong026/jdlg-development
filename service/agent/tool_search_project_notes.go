package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"service/model"
)

const searchProjectNotesParameters = `{"type":"object","properties":{"query":{"type":"string","minLength":1,"maxLength":200},"limit":{"type":"integer","minimum":1,"maximum":8}},"required":["query","limit"],"additionalProperties":false}`

// A search result is useful as evidence, not as a second full project-context
// channel. The outer response is also limited by searchToolOutputMaxBytes.
const searchProjectNoteBodyLimit = 4 << 10

type SearchProjectNotesTool struct{ Projects *ProjectContextService }

func NewSearchProjectNotesTool(projects *ProjectContextService) *SearchProjectNotesTool {
	return &SearchProjectNotesTool{Projects: projects}
}

func (*SearchProjectNotesTool) Definitions() []ToolDefinition {
	return []ToolDefinition{{Name: "search_project_notes", Description: "搜索用户已明确绑定到当前会话的项目笔记。没有绑定项目时不能搜索，也不能读取其他项目或其他账号的笔记。", Parameters: json.RawMessage(searchProjectNotesParameters)}}
}

func SearchProjectNotesToolSpec() ToolSpec {
	return ToolSpec{Label: "搜索项目笔记", Timeout: 15 * time.Second}
}

func truncateSearchProjectNoteBody(value string) (string, bool) {
	value = strings.ToValidUTF8(value, "�")
	if len(value) <= searchProjectNoteBodyLimit {
		return value, false
	}
	raw := []byte(value[:searchProjectNoteBodyLimit])
	for len(raw) > 0 && !utf8.Valid(raw) {
		raw = raw[:len(raw)-1]
	}
	return string(raw), true
}

func (t *SearchProjectNotesTool) Advance(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
	if t == nil || t.Projects == nil || ctx == nil || in.Claim.Run.UserID <= 0 || in.Claim.Run.ConversationID <= 0 {
		return ToolOutcome{}, ErrUnavailable
	}
	query, limit, err := parseSearchTemplates(in.Call.Arguments)
	if err != nil {
		return ToolOutcome{Status: "failed", ErrorCode: "tool_result_invalid", ErrorMessage: runProcessorMessage("tool_result_invalid")}, nil
	}
	bound, err := t.Projects.Store.GetByConversationID(ctx, in.Claim.Run.UserID, in.Claim.Run.ConversationID)
	if errors.Is(err, model.ErrAgentProjectContextNotFound) {
		return ToolOutcome{Status: "failed", ErrorCode: "project_not_bound", ErrorMessage: "请先由用户在项目中明确绑定后再查询笔记"}, nil
	}
	if err != nil {
		return ToolOutcome{}, err
	}
	notes, err := t.Projects.SearchNotes(ctx, in.Claim.Run.UserID, bound.ConversationNo, query, limit)
	if errors.Is(err, model.ErrAgentProjectContextNotFound) {
		return ToolOutcome{Status: "failed", ErrorCode: "project_not_bound", ErrorMessage: "项目当前不可访问，请由用户重新确认绑定"}, nil
	}
	if err != nil {
		return ToolOutcome{}, err
	}
	type resultNote struct {
		ID              string    `json:"note_id"`
		Title           string    `json:"title"`
		Body            string    `json:"body"`
		BodyTruncated   bool      `json:"body_truncated,omitempty"`
		UpdatedAt       time.Time `json:"updated_at"`
		Source          string    `json:"source"`
		MiniProgramPath string    `json:"mini_program_path"`
	}
	type output struct {
		ProjectID             string       `json:"project_id"`
		Query                 string       `json:"query"`
		Notes                 []resultNote `json:"notes"`
		Source                string       `json:"source"`
		SourceMiniProgramPath string       `json:"source_mini_program_path"`
		BoundAt               time.Time    `json:"bound_at"`
	}
	projectPath := "/pages/projectnotes/projectnotes?project_id=" + url.QueryEscape(bound.ProjectID)
	result := output{
		ProjectID:             bound.ProjectID,
		Query:                 query,
		Notes:                 make([]resultNote, 0, len(notes)),
		Source:                "project_notes_live",
		SourceMiniProgramPath: projectPath,
		BoundAt:               bound.BoundAt,
	}
	for _, note := range notes {
		body, truncated := truncateSearchProjectNoteBody(note.Body)
		candidate := result
		candidate.Notes = append(append([]resultNote(nil), result.Notes...), resultNote{
			ID:              note.ID,
			Title:           note.Title,
			Body:            body,
			BodyTruncated:   truncated,
			UpdatedAt:       note.UpdatedAt,
			Source:          "project_notes_live",
			MiniProgramPath: projectPath + "&note_id=" + url.QueryEscape(note.ID),
		})
		raw, marshalErr := json.Marshal(candidate)
		if marshalErr != nil {
			return ToolOutcome{}, marshalErr
		}
		if len(raw) <= searchToolOutputMaxBytes {
			result = candidate
		}
	}
	body, err := json.Marshal(result)
	if err != nil {
		return ToolOutcome{}, err
	}
	if len(body) > searchToolOutputMaxBytes {
		return ToolOutcome{}, ErrToolResultInvalid
	}
	return ToolOutcome{Status: "completed", Output: body}, nil
}
