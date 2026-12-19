package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"service/model"
)

const buildReportParameters = `{
  "type":"object",
  "properties":{
    "title":{"type":"string","maxLength":80},
    "subtitle":{"type":["string","null"],"maxLength":128},
    "date":{"type":["string","null"],"maxLength":64},
    "report_type":{"type":"string","enum":["work_report","market_analysis","business_plan","general_report"]},
    "sections":{"type":"array","maxItems":12,"items":{
      "type":"object",
      "properties":{
        "kind":{"type":"string","enum":["summary","body","table"]},
        "title":{"type":"string","maxLength":128},
        "content":{"type":"string","maxLength":32768}
      },
      "required":["kind","title","content"],"additionalProperties":false
    }}
  },
  "required":["title","subtitle","date","report_type","sections"],
  "additionalProperties":false
}`

// BuildReportTool publishes one self-contained report per run. Report contents
// come from this invocation only, never from a conversation's design state.
type BuildReportTool struct {
	renderer      ProposalRenderer
	Publish       func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error)
	FindPublished func(context.Context, int64, int64, int64) (*model.AgentDocument, error)
}

func NewBuildReportTool(renderer ProposalRenderer) *BuildReportTool {
	return &BuildReportTool{renderer: renderer}
}

func (*BuildReportTool) Definitions() []ToolDefinition {
	return []ToolDefinition{{
		Name: "build_report", Parameters: json.RawMessage(buildReportParameters),
		Description: "将本次通用报告的完整内容一次排版为一份 PDF。工作汇报 work_report 写成果、问题与下一步，市场分析 market_analysis 写范围、依据、比较和建议，商业计划书 business_plan 写需求、产品、经营方式、里程碑与风险，其他文档 general_report 按用户目的编排。仅使用有依据的事实和数据，标明假设，不编造来源。标题最多 80 字，无副标题或日期填 null。按阅读顺序写 2 到 12 节，首节且仅首节为 summary，至少一节 body。正文使用纯文本分段，表格独占一节 table，使用 2 到 8 列的 Markdown 竖线表格，包含表头、分隔行和数据，列数一致。不可用于建筑设计方案册。",
	}}
}

func BuildReportToolSpec() ToolSpec {
	return ToolSpec{Label: "生成 PDF 报告", Timeout: 2 * time.Minute}
}

func validReportText(value any, limit int, multiline bool) bool {
	text, ok := value.(string)
	if !ok || strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > limit {
		return false
	}
	for _, r := range text {
		if multiline && (r == '\n' || r == '\r' || r == '\t') {
			continue
		}
		if unicode.IsControl(r) || r == utf8.RuneError {
			return false
		}
	}
	return true
}

// Each table section contains one complete table. Catch ragged rows here so
// the model can correct its arguments before running the PDF subprocess.
func validReportTable(content string) bool {
	if strings.Contains(content, `\|`) {
		return false
	}
	rows := strings.Split(strings.TrimSpace(content), "\n")
	if len(rows) < 3 {
		return false
	}
	columns := 0
	for i, row := range rows {
		row = strings.TrimSpace(row)
		cells := strings.Split(strings.TrimSuffix(strings.TrimPrefix(row, "|"), "|"), "|")
		if i == 0 {
			columns = len(cells)
		}
		if columns < 2 || columns > 8 || len(cells) != columns {
			return false
		}
		nonempty := false
		for _, cell := range cells {
			cell = strings.TrimSpace(cell)
			if i == 0 && cell == "" {
				return false
			}
			if i == 1 {
				divider := strings.TrimSuffix(strings.TrimPrefix(cell, ":"), ":")
				if divider == "" || strings.Trim(divider, "-") != "" {
					return false
				}
			}
			nonempty = nonempty || cell != ""
		}
		if !nonempty {
			return false
		}
	}
	return true
}

func reportSnapshot(raw json.RawMessage) (map[string]any, error) {
	obj, err := responsesJSONObject(raw, responsesMaxToolBytes)
	if err != nil || len(obj) != 5 || !validReportText(obj["title"], 80, false) || len(obj["title"].(string)) > 240 {
		return nil, ErrToolResultInvalid
	}
	switch obj["report_type"] {
	case "work_report", "market_analysis", "business_plan", "general_report":
	default:
		return nil, ErrToolResultInvalid
	}
	for key, limit := range map[string]int{"subtitle": 128, "date": 64} {
		value, ok := obj[key]
		if !ok || value != nil && !validReportText(value, limit, false) {
			return nil, ErrToolResultInvalid
		}
		if value == nil {
			delete(obj, key)
		}
	}
	sections, ok := obj["sections"].([]any)
	if !ok || len(sections) < 2 || len(sections) > 12 {
		return nil, ErrToolResultInvalid
	}
	hasBody := false
	for i, item := range sections {
		section, ok := item.(map[string]any)
		if !ok || len(section) != 3 || !validReportText(section["title"], 128, false) ||
			!validReportText(section["content"], 32768, true) || (i == 0) != (section["kind"] == "summary") {
			return nil, ErrToolResultInvalid
		}
		switch section["kind"] {
		case "summary":
		case "body":
			hasBody = true
		case "table":
			if !validReportTable(section["content"].(string)) {
				return nil, ErrToolResultInvalid
			}
		default:
			return nil, ErrToolResultInvalid
		}
	}
	if !hasBody {
		return nil, ErrToolResultInvalid
	}
	obj["pages"] = []proposalPage{}
	obj["assets"] = map[string]map[string]string{}
	return obj, nil
}

func (t *BuildReportTool) Advance(ctx context.Context, in ToolInvocation) (ToolOutcome, error) {
	if t == nil || t.renderer == nil || t.Publish == nil || t.FindPublished == nil || ctx == nil {
		return ToolOutcome{}, ErrUnavailable
	}
	run, target := in.Claim.Run, in.FrozenTarget
	if !in.FrozenExecution || target == nil || target.Decision != "execute" || target.Plan.Domain != "general" ||
		target.Plan.Workflow != "general_document" || target.Plan.ExpectedOutput != "pdf" || model.ValidateAgentIntentRecord(*target) != nil ||
		run.ID <= 0 || run.UserID <= 0 || run.ConversationID <= 0 || run.LeaseOwner == "" ||
		in.Call.Name != "build_report" || !responsesSafeID(in.Call.CallID) || in.ExecutionID != runToolExecutionID(run.ID, in.Call.CallID) {
		return ToolOutcome{}, model.ErrAgentIntentInvalid
	}
	if in.CancelRequested || errors.Is(ctx.Err(), context.Canceled) {
		return ToolOutcome{Status: "cancelled"}, nil
	}
	snapshot, err := reportSnapshot(in.Call.Arguments)
	if err != nil {
		return buildDocumentFailure("report_arguments_invalid"), nil
	}
	title := snapshot["title"].(string)
	complete := func(doc *model.AgentDocument) (ToolOutcome, error) {
		if doc == nil || doc.UserID != run.UserID || doc.ConversationID != run.ConversationID || doc.RunID != run.ID ||
			doc.VersionNo == 0 || !model.IsAgentDocumentNo(doc.DocumentNo) || doc.Title != title {
			return buildDocumentFailure("document_unavailable"), nil
		}
		return buildDocumentComplete(doc)
	}
	// A completed publication may have outlived its acknowledgement. Only a
	// durably absent record permits another render and publish.
	doc, err := t.FindPublished(ctx, run.UserID, run.ConversationID, run.ID)
	if err == nil {
		return complete(doc)
	}
	if !errors.Is(err, model.ErrAgentDocumentNotFound) {
		// The publication may already exist. Retry this execution ID until
		// storage can confirm whether a new write is safe.
		return ToolOutcome{}, err
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		return ToolOutcome{}, err
	}
	pdf, err := t.renderer.Render(ctx, encoded, proposalRenderMode)
	if err != nil || ctx.Err() != nil || !bytes.HasPrefix(pdf, []byte("%PDF-")) || len(pdf) > model.AgentDocumentMaxPDFBytes {
		return buildDocumentFailure("document_unavailable"), nil
	}
	doc, err = t.Publish(ctx, in, pdf, title)
	if err != nil || doc == nil {
		doc, err = t.FindPublished(ctx, run.UserID, run.ConversationID, run.ID)
		if errors.Is(err, model.ErrAgentDocumentNotFound) {
			return buildDocumentFailure("document_unavailable"), nil
		}
		if err != nil {
			// The commit may have succeeded. Reconcile this same invocation on
			// the processor's normal retry path instead of asking for a new PDF.
			return ToolOutcome{}, err
		}
	}
	return complete(doc)
}
