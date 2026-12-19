package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"service/model"
)

const reportToolArgs = `{"title":"门店周报","subtitle":null,"date":null,"report_type":"work_report","sections":[{"kind":"summary","title":"摘要","content":"本周完成 3 项回访。"},{"kind":"table","title":"分组情况","content":"|分组|已完成|\n|:---|---:|\n|一组|3|"},{"kind":"body","title":"下周安排","content":"周一核对记录。"}]}`

func reportToolInvocation(t *testing.T) ToolInvocation {
	t.Helper()
	in := buildDocInv(t, json.RawMessage(reportToolArgs), nil)
	in.Call.Name = "build_report"
	in.ExecutionID = runToolExecutionID(in.Claim.Run.ID, in.Call.CallID)
	in.Tasks = nil
	in.FrozenExecution = true
	in.FrozenTarget = &model.AgentIntentRecord{Version: 1, Decision: "execute", Plan: model.AgentIntentPlan{
		Domain: "general", Action: "generate", Workflow: "general_document", ExpectedOutput: "pdf", Scope: "single",
	}}
	return in
}

func reportToolDocument() *model.AgentDocument {
	return &model.AgentDocument{UserID: 41, ConversationID: 50, RunID: 9, DocumentNo: "doc_" + strings.Repeat("a", 32), Title: "门店周报", VersionNo: 3, ObjectKey: "private.pdf", CoverObjectKey: "private.png"}
}

func reportToolNotFound(context.Context, int64, int64, int64) (*model.AgentDocument, error) {
	return nil, model.ErrAgentDocumentNotFound
}

func TestBuildReportPublishesWithoutDesignState(t *testing.T) {
	for _, kind := range []string{"work_report", "market_analysis", "business_plan", "general_report"} {
		t.Run(kind, func(t *testing.T) {
			renderer := &proposalRenderFake{pdf: []byte("%PDF-1.4 content")}
			tool := NewBuildReportTool(renderer)
			tool.FindPublished = reportToolNotFound
			tool.Publish = func(_ context.Context, in ToolInvocation, pdf []byte, title string) (*model.AgentDocument, error) {
				if !bytes.Equal(pdf, renderer.pdf) || title != "门店周报" || in.Claim.Run.ID != 9 {
					t.Fatal("incorrect publication")
				}
				return reportToolDocument(), nil
			}
			registry := NewToolRegistry()
			if err := registry.Register(tool, BuildReportToolSpec()); err != nil {
				t.Fatal(err)
			}
			registry.Enable("build_report")
			if len(registry.Definitions()) != 1 || registry.StepName("build_report_1") == "" {
				t.Fatal("missing registered report")
			}
			in := reportToolInvocation(t)
			in.Call.Arguments = json.RawMessage(strings.Replace(reportToolArgs, "work_report", kind, 1))
			out, err := registry.Advance(context.Background(), in)
			if err != nil || out.Status != "completed" || renderer.calls != 1 || !bytes.Contains(out.Output, []byte(reportToolDocument().DocumentNo)) || bytes.Contains(out.Output, []byte("private")) {
				t.Fatalf("report result: %+v %v", out, err)
			}
			snapshot, err := responsesJSONObject(renderer.snapshot, 128<<10)
			if err != nil || len(snapshot) != 5 || snapshot["report_type"] != kind || len(snapshot["assets"].(map[string]any)) != 0 || len(snapshot["pages"].([]any)) != 0 || len(snapshot["sections"].([]any)) != 3 {
				t.Fatalf("unexpected report snapshot: %s", renderer.snapshot)
			}
		})
	}
}

func TestBuildReportRejectsInvalidOrArchitecturalInputs(t *testing.T) {
	renderer := &proposalRenderFake{}
	tool := NewBuildReportTool(renderer)
	tool.FindPublished = reportToolNotFound
	tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
		t.Fatal("invalid report published")
		return nil, nil
	}
	for name, patch := range map[string][2]string{
		"extra asset":           {`"title":"门店周报"`, `"assets":{},"title":"门店周报"`},
		"missing null field":    {`"subtitle":null,`, ""},
		"duplicate section key": {`"title":"摘要"`, `"title":"摘要","title":"摘要"`},
		"room reference":        {`"title":"摘要"`, `"title":"摘要","target_id":"D1P1R2"`},
		"path":                  {`"title":"下周安排"`, `"title":"下周安排","path":"/private/file"`},
		"missing summary":       {"summary", "body"},
		"summary twice":         {"body", "summary"},
		"no body":               {`,{"kind":"body","title":"下周安排","content":"周一核对记录。"}`, ""},
		"empty body":            {"周一核对记录。", "  "},
		"control in body":       {"周一核对记录。", `\u0000`},
		"invalid table header":  {"|分组|已完成|", "|分组||"},
		"no divider":            {"|:---|---:|", "|a|b|"},
		"missing column":        {"|一组|3|", "|一组|"},
		"empty row":             {"|一组|3|", "|||"},
		"no rows":               {`\n|一组|3|`, ""},
		"bad type":              {"work_report", "design_document"},
		"too long title":        {"门店周报", strings.Repeat("项", 81)},
		"byte limit":            {"门店周报", strings.Repeat("𠮷", 61)},
		"too many sections":     {`]}`, strings.Repeat(`,{"kind":"body","title":"补充","content":"进展"}`, 10) + `]}`},
		"payload limit":         {"周一核对记录。", strings.Repeat("项", responsesMaxToolBytes/3)},
	} {
		t.Run(name, func(t *testing.T) {
			in := reportToolInvocation(t)
			in.Call.Arguments = json.RawMessage(strings.Replace(reportToolArgs, patch[0], patch[1], 1))
			if !json.Valid(in.Call.Arguments) || string(in.Call.Arguments) == reportToolArgs {
				t.Fatal("invalid test fixture")
			}
			out, err := tool.Advance(context.Background(), in)
			if err != nil || out.ErrorCode != "report_arguments_invalid" || out.Status != "failed" || renderer.calls != 0 {
				t.Fatalf("invalid report accepted: %+v %v", out, err)
			}
		})
	}
}

func TestBuildReportReplayAndLostCommitUseOnlyOwnedReceipt(t *testing.T) {
	renderer := &proposalRenderFake{pdf: []byte("%PDF-1.4 content")}
	tool := NewBuildReportTool(renderer)
	var stored *model.AgentDocument
	published := 0
	tool.FindPublished = func(_ context.Context, user, conversation, run int64) (*model.AgentDocument, error) {
		if user != 41 || conversation != 50 || run != 9 {
			t.Fatal("missing receipt scope")
		}
		if stored == nil {
			return nil, model.ErrAgentDocumentNotFound
		}
		return stored, nil
	}
	tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
		published++
		stored = reportToolDocument()
		return nil, errors.New("commit response lost")
	}
	for i := 0; i < 2; i++ {
		out, err := tool.Advance(context.Background(), reportToolInvocation(t))
		if err != nil || out.Status != "completed" || renderer.calls != 1 || published != 1 || !bytes.Contains(out.Output, []byte(stored.DocumentNo)) {
			t.Fatalf("publication repeated or lost: %+v %v", out, err)
		}
	}
	for _, corrupt := range []func(*model.AgentDocument){
		func(d *model.AgentDocument) { d.UserID++ },
		func(d *model.AgentDocument) { d.ConversationID++ },
		func(d *model.AgentDocument) { d.RunID++ },
		func(d *model.AgentDocument) { d.DocumentNo = "bad" },
		func(d *model.AgentDocument) { d.VersionNo = 0 },
		func(d *model.AgentDocument) { d.Title = "" },
		func(d *model.AgentDocument) { d.Title = "错误的报告" },
	} {
		stored = reportToolDocument()
		corrupt(stored)
		out, err := tool.Advance(context.Background(), reportToolInvocation(t))
		if err != nil || out.ErrorCode != "document_unavailable" || len(out.Output) > 0 || renderer.calls != 1 || published != 1 {
			t.Fatalf("bad receipt used: %+v %v", out, err)
		}
	}
}

func TestBuildReportWaitsForUncertainCommitAndNeverPublishesTwice(t *testing.T) {
	renderer := &proposalRenderFake{pdf: []byte("%PDF-1.4 content")}
	tool := NewBuildReportTool(renderer)
	unavailable := errors.New("unable to read receipt")
	reads, writes := 0, 0
	tool.FindPublished = func(context.Context, int64, int64, int64) (*model.AgentDocument, error) {
		reads++
		switch reads {
		case 1:
			return nil, model.ErrAgentDocumentNotFound
		case 2, 3:
			return nil, unavailable
		}
		return reportToolDocument(), nil
	}
	tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
		writes++
		return nil, errors.New("commit response lost")
	}
	in := reportToolInvocation(t)
	if out, err := tool.Advance(context.Background(), in); !errors.Is(err, unavailable) || out.Status != "" {
		t.Fatalf("uncertain commit treated as a final outcome: %+v %v", out, err)
	}
	if out, err := tool.Advance(context.Background(), in); !errors.Is(err, unavailable) || out.Status != "" || writes != 1 || renderer.calls != 1 {
		t.Fatalf("temporary lookup error lost the pending delivery: %+v %v", out, err)
	}
	if out, err := tool.Advance(context.Background(), in); err != nil || out.Status != "completed" || writes != 1 || renderer.calls != 1 {
		t.Fatalf("receipt replay rendered or published twice: %+v %v", out, err)
	}
}

func TestBuildReportAuthorizesBeforeLookupOrPublication(t *testing.T) {
	tool := NewBuildReportTool(&proposalRenderFake{})
	tool.FindPublished = func(context.Context, int64, int64, int64) (*model.AgentDocument, error) {
		t.Fatal("unauthorized lookup")
		return nil, nil
	}
	tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
		t.Fatal("unauthorized publication")
		return nil, nil
	}
	for _, mutate := range []func(*ToolInvocation){
		func(in *ToolInvocation) { in.FrozenExecution = false },
		func(in *ToolInvocation) { in.FrozenTarget = nil },
		func(in *ToolInvocation) { in.FrozenTarget.Decision = "answer" },
		func(in *ToolInvocation) { in.FrozenTarget.Plan.Domain = "architecture" },
		func(in *ToolInvocation) { in.FrozenTarget.Plan.Workflow = "design_document" },
		func(in *ToolInvocation) { in.FrozenTarget.Plan.ExpectedOutput = "text" },
		func(in *ToolInvocation) { in.Claim.Run.UserID = 0 },
		func(in *ToolInvocation) { in.Claim.Run.ID = 0 },
		func(in *ToolInvocation) { in.Claim.Run.LeaseOwner = "" },
		func(in *ToolInvocation) { in.ExecutionID = "foreign" },
	} {
		in := reportToolInvocation(t)
		mutate(&in)
		if _, err := tool.Advance(context.Background(), in); !errors.Is(err, model.ErrAgentIntentInvalid) {
			t.Fatalf("missing guard: %v", err)
		}
	}
	in := reportToolInvocation(t)
	in.CancelRequested = true
	if out, err := tool.Advance(context.Background(), in); err != nil || out.Status != "cancelled" {
		t.Fatalf("ignored cancellation: %+v %v", out, err)
	}
}

func TestBuildReportRejectsUnknownDeliveryAndRenderFailure(t *testing.T) {
	renderer := &proposalRenderFake{err: ErrProposalPDFProcess}
	tool := NewBuildReportTool(renderer)
	tool.Publish = func(context.Context, ToolInvocation, []byte, string) (*model.AgentDocument, error) {
		t.Fatal("failed PDF published")
		return nil, nil
	}
	tool.FindPublished = func(context.Context, int64, int64, int64) (*model.AgentDocument, error) {
		return nil, errors.New("database unavailable")
	}
	out, err := tool.Advance(context.Background(), reportToolInvocation(t))
	if err == nil || out.Status != "" || renderer.calls != 0 {
		t.Fatalf("uncertain lookup was retried as a write: %+v %v", out, err)
	}
	tool.FindPublished = reportToolNotFound
	out, err = tool.Advance(context.Background(), reportToolInvocation(t))
	if err != nil || out.ErrorCode != "document_unavailable" || renderer.calls != 1 {
		t.Fatalf("failed render accepted: %+v %v", out, err)
	}
}

func TestBuildReportRealRendererAndReceipt(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable")
	}
	script, err := filepath.Abs("../designproposalpdf/render.py")
	if err != nil {
		t.Fatal(err)
	}
	renderer, err := NewProposalPDFRenderer(ProposalPDFConfig{PythonPath: python, ScriptPath: script})
	if err != nil {
		t.Fatal(err)
	}
	tool := NewBuildReportTool(renderer)
	tool.FindPublished = reportToolNotFound
	tool.Publish = func(_ context.Context, _ ToolInvocation, pdf []byte, title string) (*model.AgentDocument, error) {
		if !bytes.HasPrefix(pdf, []byte("%PDF-")) || title != "门店周报" {
			t.Fatal("missing PDF")
		}
		return reportToolDocument(), nil
	}
	in := reportToolInvocation(t)
	in.Call.Arguments = json.RawMessage(strings.Replace(reportToolArgs, `"subtitle":null,"date":null`, `"subtitle":"销售一组","date":"2026年12月"`, 1))
	if out, err := tool.Advance(context.Background(), in); err != nil || out.Status != "completed" {
		t.Fatalf("real report unavailable: %+v %v", out, err)
	}
}
