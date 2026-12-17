package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"service/model"
)

// A one-page text PDF or image-only scan. Keep real xrefs, so the same
// fixtures can be checked with an independent PDF reader.
func analysisPDF(text string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	stream := "BT /F1 18 Tf 30 70 Td (" + text + ") Tj ET\n"
	if text == "" {
		stream = "q 80 0 0 80 10 10 cm BI /W 2 /H 2 /BPC 8 /CS /G /F /AHx ID 00FFFF00> EI Q\n"
	}
	var offsets []int
	for i, obj := range []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 1 /Kids [3 0 R] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 180 120] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(stream), stream),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	} {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, n := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return b.Bytes()
}

func TestAgentPDFAnalysisSameName(t *testing.T) {
	f := newProcessorTestFixture(t, nil)
	files, repo, _ := attachmentTestService()
	f.p.files = files
	intentTestV2(t, f)
	originals := [][]byte{analysisPDF("Room A"), analysisPDF("Room B"), analysisPDF("")}
	const name = "设计资料.pdf"
	plan := intentTestPlan()
	plan.Action, plan.Workflow, plan.AnalysisOnly, plan.ExpectedOutput, plan.ExpectedCount = "analyze", "general", true, "text", nil
	f.editState(t, func(r *model.AgentRunRecord, s *RunExecutionContext) {
		s.Prompt = "依次解释这几份同名图纸，不要生图"
		r.Run.UserPrompt = s.Prompt
		for _, data := range originals {
			a, e := files.Upload(context.Background(), r.Run.UserID, "", name, data)
			if e != nil {
				t.Fatal(e)
			}
			row := repo.rows[a.AttachmentID]
			plan.AttachmentIDs = append(plan.AttachmentIDs, a.AttachmentID)
			r.Request.AttachmentIDs = append(r.Request.AttachmentIDs, a.AttachmentID)
			s.Attachments = append(s.Attachments, RunAttachmentRef{row.AttachmentNo, row.FileName, row.MIMEType, row.FileKind, row.FileSize, row.SHA256})
		}
	})
	f.responder.fn = func(_ context.Context, req ResponsesRequest, _ func(string) error, n int) (*ResponsesResult, error) {
		if len(req.Tools) != 0 || n > 2 || req.IntentFormat != (n == 1) {
			t.Fatal("extra tool or model request")
		}
		params, _, e := buildResponsesParams(req)
		if e != nil {
			t.Fatal(e)
		}
		raw, e := json.Marshal(params)
		if e != nil {
			t.Fatal(e)
		}
		var wire struct {
			Input []struct {
				Content []struct {
					Type, Text, Filename string
					Data                 string `json:"file_data"`
				}
			}
		}
		if json.Unmarshal(raw, &wire) != nil || len(wire.Input) != 1 || len(wire.Input[0].Content) != len(originals)+1 {
			t.Fatal("PDF dropped from request")
		}
		content := wire.Input[0].Content
		for i, id := range plan.AttachmentIDs {
			part := content[i+1]
			if part.Type != "input_file" || part.Data != "data:application/pdf;base64,"+base64.StdEncoding.EncodeToString(originals[i]) {
				t.Fatal("original PDF bytes missing or swapped")
			}
			if !strings.Contains(content[0].Text, id) || part.Filename != id+".pdf" {
				t.Fatalf("same-name source not bound to attachment %d, request %d", i+1, n)
			}
		}
		if strings.Count(content[0].Text, name) != len(originals) {
			t.Fatal("original name missing from catalog")
		}
		if n == 1 {
			return processorTestResult(n, intentTestJSON(t, plan)), nil
		}
		if !strings.Contains(req.Instructions+content[0].Text, "文字无法核实") {
			t.Fatal("scan without readable text needs an explicit uncertainty rule")
		}
		return processorTestResult(n, "虚拟答复"), nil
	}
	f.run(t)
	r, _, _ := f.repo.snapshot()
	if f.responder.calls.Load() != 2 || r.Run.Status != model.AgentRunStatusCompleted {
		t.Fatal(r.Run.ErrorCode, r.Run.Status)
	}
	for i, id := range plan.AttachmentIDs {
		file, e := files.Read(context.Background(), r.Run.UserID, id)
		if e != nil || file.FileName != name || !bytes.Equal(file.Data, originals[i]) {
			t.Fatal("stored PDF changed")
		}
	}
}

func TestAgentPDFAnalysisCannotReadForeignFile(t *testing.T) {
	f := newProcessorTestFixture(t, nil)
	intentTestV2(t, f)
	files, repo, storage := attachmentTestService()
	f.p.files = files
	f.editState(t, func(r *model.AgentRunRecord, s *RunExecutionContext) {
		v, e := files.Upload(context.Background(), r.Run.UserID+1, "", "设计资料.pdf", analysisPDF("Room A"))
		if e != nil {
			t.Fatal(e)
		}
		a := repo.rows[v.AttachmentID]
		r.Request.AttachmentIDs = []string{a.AttachmentNo}
		s.Attachments = []RunAttachmentRef{{a.AttachmentNo, a.FileName, a.MIMEType, a.FileKind, a.FileSize, a.SHA256}}
	})
	f.run(t)
	r, _, _ := f.repo.snapshot()
	if storage.getCalls != 0 || f.responder.calls.Load() != 0 || r.Run.ErrorCode != "files_unavailable" {
		t.Fatal("foreign input was not rejected before reading")
	}
}

func TestAgentPDFAnalysisSingleFileAndBadAlias(t *testing.T) {
	pdf := responsesTestAttachment("图纸.pdf", "pdf", "application/pdf", analysisPDF("Room A"))
	pdf.AttachmentID = "att_" + strings.Repeat("1", 32)
	raw, err := BuildResponsesUserMessage("只解读", []AttachmentInput{pdf})
	if err != nil || !strings.Contains(string(raw), `"filename":"图纸.pdf"`) {
		t.Fatal("single PDF contract changed")
	}
	pdf.AttachmentID = "../outside"
	_, err = BuildResponsesUserMessage("只解读", []AttachmentInput{pdf, pdf})
	responsesAssertError(t, err, "invalid_input")
}
