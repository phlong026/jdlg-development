package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"service/model"
)

type publishedTemplateSearchStub struct{ rows []*model.Template }

func (s publishedTemplateSearchStub) SearchPublished(context.Context, string, int) ([]*model.Template, error) {
	return s.rows, nil
}

func TestSearchToolSchemasUseResponsesStrictContract(t *testing.T) {
	tools := []ToolDefinition{NewSearchTemplatesTool(publishedTemplateSearchStub{}).Definitions()[0], NewSearchProjectNotesTool(NewProjectContextService(&projectContextMemoryStore{})).Definitions()[0]}
	_, _, err := buildResponsesParams(ResponsesRequest{ModelID: "test-model", Instructions: "test", InputItems: []json.RawMessage{json.RawMessage(`{"type":"message","role":"user","content":"test"}`)}, Tools: tools})
	if err != nil {
		t.Fatalf("search schemas rejected by Responses strict builder: %v", err)
	}
	for _, tool := range tools {
		var schema struct {
			Required []string `json:"required"`
		}
		if err := json.Unmarshal(tool.Parameters, &schema); err != nil {
			t.Fatal(err)
		}
		if len(schema.Required) != 2 || schema.Required[0] != "query" || schema.Required[1] != "limit" {
			t.Fatalf("%s does not require every property: %#v", tool.Name, schema.Required)
		}
	}
}

func TestSearchArgumentsRequireExplicitBoundedLimit(t *testing.T) {
	for _, raw := range []string{`{"query":"新中式"}`, `{"query":"新中式","limit":0}`, `{"query":"新中式","limit":9}`, `{"query":"新中式","limit":1.5}`, `{"query":"新中式","limit":"1"}`} {
		if _, _, err := parseSearchTemplates(json.RawMessage(raw)); err == nil {
			t.Fatalf("accepted invalid args: %s", raw)
		}
	}
	query, limit, err := parseSearchTemplates(json.RawMessage(`{"query":"新中式","limit":3}`))
	if err != nil || query != "新中式" || limit != 3 {
		t.Fatalf("valid args parsed as %q %d %v", query, limit, err)
	}
}

func TestSearchTemplatesReturnsPublicSourceAndMiniProgramPathsWithinBudget(t *testing.T) {
	tool := NewSearchTemplatesTool(publishedTemplateSearchStub{rows: []*model.Template{
		{ID: 7, Name: "新中式院落", Category: "villa", Description: "公开说明", Status: "published", PublishScope: "square"},
		{ID: 8, Name: "不应出现", Category: "villa", Description: "草稿", Status: "draft", PublishScope: "square"},
	}})
	out, err := tool.Advance(context.Background(), ToolInvocation{Call: ToolCall{Arguments: json.RawMessage(`{"query":"新中式","limit":2}`)}})
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "completed" || len(out.Output) > searchToolOutputMaxBytes {
		t.Fatalf("outcome=%+v", out)
	}
	var value struct {
		Source                string `json:"source"`
		SourceMiniProgramPath string `json:"source_mini_program_path"`
		Templates             []struct {
			ID              int64  `json:"template_id"`
			Source          string `json:"source"`
			MiniProgramPath string `json:"mini_program_path"`
		} `json:"templates"`
	}
	if err := json.Unmarshal(out.Output, &value); err != nil {
		t.Fatal(err)
	}
	if value.Source != "template_square_published" || value.SourceMiniProgramPath != "/pages/template/template" || len(value.Templates) != 1 || value.Templates[0].ID != 7 || value.Templates[0].Source != "template_square_published" || value.Templates[0].MiniProgramPath != "/pages/templatesquaredetails/templatesquaredetails?id=7" {
		t.Fatalf("unexpected public template result: %s", out.Output)
	}
}

func TestSearchTemplatesSkipsOversizedRowsInsteadOfExceedingOutputBudget(t *testing.T) {
	tool := NewSearchTemplatesTool(publishedTemplateSearchStub{rows: []*model.Template{
		{ID: 7, Name: "超大", Category: "villa", Description: strings.Repeat("x", searchToolOutputMaxBytes), Status: "published", PublishScope: "square"},
		{ID: 8, Name: "保留", Category: "villa", Description: "可用结果", Status: "published", PublishScope: "square"},
	}})
	out, err := tool.Advance(context.Background(), ToolInvocation{Call: ToolCall{Arguments: json.RawMessage(`{"query":"结果","limit":2}`)}})
	if err != nil || len(out.Output) > searchToolOutputMaxBytes || !strings.Contains(string(out.Output), `"template_id":8`) || strings.Contains(string(out.Output), `"template_id":7`) {
		t.Fatalf("outcome=%+v err=%v", out, err)
	}
}

func TestSearchProjectNotesReturnsLiveSourcePathsAndBoundsBodies(t *testing.T) {
	store := &projectContextMemoryStore{}
	svc := NewProjectContextService(store)
	projectID := "project A/1"
	notes := []ProjectContextNote{{ID: "note A/1", Title: "客厅", Body: strings.Repeat("正文", 1300), UpdatedAt: time.Unix(1, 0)}}
	svc.SetProjectResolver(func(_ context.Context, _ int64, gotProjectID string) (ProjectBindingInput, error) {
		if gotProjectID != projectID {
			t.Fatalf("resolver project = %q", gotProjectID)
		}
		return ProjectBindingInput{ProjectID: projectID, Project: ProjectContextProject{Name: "张宅"}, Notes: notes}, nil
	})
	if _, err := svc.Bind(context.Background(), 8, "conv_0123456789abcdef0123456789abcdef", ProjectBindingInput{ProjectID: projectID, Project: ProjectContextProject{Name: "张宅"}, Notes: notes}); err != nil {
		t.Fatal(err)
	}
	tool := NewSearchProjectNotesTool(svc)
	out, err := tool.Advance(context.Background(), ToolInvocation{Claim: model.AgentRunClaim{AgentRunRecord: model.AgentRunRecord{Run: model.AgentRun{UserID: 8, ConversationID: 4}}}, Call: ToolCall{Arguments: json.RawMessage(`{"query":"正文","limit":1}`)}})
	if err != nil || out.Status != "completed" || len(out.Output) > searchToolOutputMaxBytes {
		t.Fatalf("outcome=%+v err=%v", out, err)
	}
	var value struct {
		ProjectID             string `json:"project_id"`
		Source                string `json:"source"`
		SourceMiniProgramPath string `json:"source_mini_program_path"`
		Notes                 []struct {
			ID              string `json:"note_id"`
			Body            string `json:"body"`
			BodyTruncated   bool   `json:"body_truncated"`
			Source          string `json:"source"`
			MiniProgramPath string `json:"mini_program_path"`
		} `json:"notes"`
	}
	if err := json.Unmarshal(out.Output, &value); err != nil {
		t.Fatal(err)
	}
	if value.ProjectID != projectID || value.Source != "project_notes_live" || value.SourceMiniProgramPath != "/pages/projectnotes/projectnotes?project_id=project+A%2F1" || len(value.Notes) != 1 || value.Notes[0].ID != "note A/1" || !value.Notes[0].BodyTruncated || len(value.Notes[0].Body) > searchProjectNoteBodyLimit || value.Notes[0].Source != "project_notes_live" || value.Notes[0].MiniProgramPath != "/pages/projectnotes/projectnotes?project_id=project+A%2F1&note_id=note+A%2F1" {
		t.Fatalf("unexpected project note result: %s", out.Output)
	}
}

func TestSearchProjectNotesUsesLiveACL(t *testing.T) {
	store := &projectContextMemoryStore{}
	svc := NewProjectContextService(store)
	allowed := true
	svc.SetProjectResolver(func(_ context.Context, _ int64, projectID string) (ProjectBindingInput, error) {
		if !allowed {
			return ProjectBindingInput{}, model.ErrAgentProjectContextNotFound
		}
		return ProjectBindingInput{ProjectID: projectID, Project: ProjectContextProject{Name: "张宅"}, Notes: []ProjectContextNote{{ID: "note_1", Title: "客厅", Body: "保留挑空"}}}, nil
	})
	if _, err := svc.Bind(context.Background(), 8, "conv_0123456789abcdef0123456789abcdef", ProjectBindingInput{ProjectID: "project_1", Project: ProjectContextProject{Name: "张宅"}}); err != nil {
		t.Fatal(err)
	}
	allowed = false
	out, err := NewSearchProjectNotesTool(svc).Advance(context.Background(), ToolInvocation{Claim: model.AgentRunClaim{AgentRunRecord: model.AgentRunRecord{Run: model.AgentRun{UserID: 8, ConversationID: 4}}}, Call: ToolCall{Arguments: json.RawMessage(`{"query":"客厅","limit":1}`)}})
	if err != nil || out.Status != "failed" || out.ErrorCode != "project_not_bound" || len(out.Output) != 0 {
		t.Fatalf("outcome=%+v err=%v", out, err)
	}
}
