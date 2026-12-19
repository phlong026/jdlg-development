package agent

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"service/model"
)

const searchTemplatesParameters = `{"type":"object","properties":{"query":{"type":"string","minLength":1,"maxLength":200},"limit":{"type":"integer","minimum":1,"maximum":8}},"required":["query","limit"],"additionalProperties":false}`

// Search results are replayed to the model, so keep each tool response well
// below the generic Responses tool-output budget.
const searchToolOutputMaxBytes = 32 << 10

type PublishedTemplateSearcher interface {
	SearchPublished(context.Context, string, int) ([]*model.Template, error)
}

type SearchTemplatesTool struct{ Templates PublishedTemplateSearcher }

func NewSearchTemplatesTool(templates PublishedTemplateSearcher) *SearchTemplatesTool {
	return &SearchTemplatesTool{Templates: templates}
}

func (*SearchTemplatesTool) Definitions() []ToolDefinition {
	return []ToolDefinition{{Name: "search_templates", Description: "搜索已发布到模板广场的公开模板。仅返回公开名称、分类、说明和预览信息，不能读取草稿、审核信息或内部提示词。", Parameters: json.RawMessage(searchTemplatesParameters)}}
}

func SearchTemplatesToolSpec() ToolSpec {
	return ToolSpec{Label: "搜索公开模板", Timeout: 15 * time.Second}
}

func parseSearchTemplates(raw json.RawMessage) (string, int, error) {
	obj, err := responsesJSONObject(raw, 8<<10)
	if err != nil || len(obj) < 1 || len(obj) > 2 {
		return "", 0, ErrToolResultInvalid
	}
	query, ok := obj["query"].(string)
	if !ok {
		return "", 0, ErrToolResultInvalid
	}
	query = strings.TrimSpace(query)
	if query == "" || len(query) > 200 {
		return "", 0, ErrToolResultInvalid
	}
	rawLimit, exists := obj["limit"]
	limitNumber, ok := rawLimit.(json.Number)
	if !exists || !ok {
		return "", 0, ErrToolResultInvalid
	}
	value, err := limitNumber.Int64()
	if err != nil || value < 1 || value > 8 {
		return "", 0, ErrToolResultInvalid
	}
	limit := int(value)
	for key := range obj {
		if key != "query" && key != "limit" {
			return "", 0, ErrToolResultInvalid
		}
	}
	return query, limit, nil
}

func (t *SearchTemplatesTool) Advance(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
	if t == nil || t.Templates == nil || ctx == nil {
		return ToolOutcome{}, ErrUnavailable
	}
	query, limit, err := parseSearchTemplates(in.Call.Arguments)
	if err != nil {
		return ToolOutcome{Status: "failed", ErrorCode: "tool_result_invalid", ErrorMessage: runProcessorMessage("tool_result_invalid")}, nil
	}
	rows, err := t.Templates.SearchPublished(ctx, query, limit)
	if err != nil {
		return ToolOutcome{}, err
	}
	type publicTemplate struct {
		ID              int64  `json:"template_id"`
		Name            string `json:"name"`
		Category        string `json:"category"`
		Description     string `json:"description"`
		Thumbnail       string `json:"thumbnail,omitempty"`
		PreviewURL      string `json:"preview_url,omitempty"`
		Free            bool   `json:"is_free"`
		Source          string `json:"source"`
		MiniProgramPath string `json:"mini_program_path"`
	}
	type output struct {
		Query                 string           `json:"query"`
		Source                string           `json:"source"`
		SourceMiniProgramPath string           `json:"source_mini_program_path"`
		Templates             []publicTemplate `json:"templates"`
	}
	result := output{
		Query:                 query,
		Source:                "template_square_published",
		SourceMiniProgramPath: "/pages/template/template",
		Templates:             make([]publicTemplate, 0, len(rows)),
	}
	for _, row := range rows {
		if row == nil || row.Status != "published" || row.PublishScope != "square" {
			// The DB query already has this predicate. Keep this second boundary in
			// case a replacement searcher accidentally returns non-public rows.
			continue
		}
		candidate := result
		candidate.Templates = append(append([]publicTemplate(nil), result.Templates...), publicTemplate{
			ID:              row.ID,
			Name:            row.Name,
			Category:        row.Category,
			Description:     row.Description,
			Thumbnail:       row.Thumbnail,
			PreviewURL:      row.PreviewURL,
			Free:            row.IsFree,
			Source:          "template_square_published",
			MiniProgramPath: "/pages/templatesquaredetails/templatesquaredetails?id=" + strconv.FormatInt(row.ID, 10),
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
