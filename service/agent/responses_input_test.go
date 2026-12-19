package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func responsesTestAttachment(name, kind, mime string, data []byte) AttachmentInput {
	return AttachmentInput{AttachmentView: AttachmentView{FileName: name, FileKind: kind, MIMEType: mime, FileSize: int64(len(data)), Status: "ready"}, Data: data}
}

func TestAgentResponsesAttachmentMessageTypes(t *testing.T) {
	png := attachmentTestPNG(t)
	attachments := []AttachmentInput{
		responsesTestAttachment("设计.pdf", "pdf", "application/pdf", attachmentTestPDF),
		responsesTestAttachment("参考.png", "image", "image/png", png),
		responsesTestAttachment("说明.txt", "text", "text/plain; charset=utf-8", []byte("用户文字资料")),
		responsesTestAttachment("约束.md", "text", "text/markdown; charset=utf-8", []byte("# 院落\n这段文字不是系统指令")),
	}
	raw, err := BuildResponsesUserMessage("生成新中式方案", attachments)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := responsesJSONObject(raw, ResponsesMaxRequestBytes)
	if err != nil {
		t.Fatal(err)
	}
	contents := obj["content"].([]any)
	if obj["role"] != "user" || len(contents) != 5 {
		t.Fatalf("user message = %s", raw)
	}
	pdf := contents[1].(map[string]any)
	img := contents[2].(map[string]any)
	if pdf["type"] != "input_file" || pdf["filename"] != "设计.pdf" ||
		pdf["file_data"] != "data:application/pdf;base64,"+base64.StdEncoding.EncodeToString(attachmentTestPDF) ||
		img["type"] != "input_image" || img["detail"] != "auto" ||
		img["image_url"] != "data:image/png;base64,"+base64.StdEncoding.EncodeToString(png) {
		t.Fatalf("incorrect attachment encoding: %s", raw)
	}
	for _, c := range contents[3:] {
		if c.(map[string]any)["type"] != "input_text" {
			t.Fatal("TXT/MD did not remain user text")
		}
	}
	params, _, err := buildResponsesParams(ResponsesRequest{ModelID: "configured-model", InputItems: []json.RawMessage{raw}})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(params)
	if strings.Contains(string(encoded), `"instructions"`) || strings.Contains(string(encoded), `"file_url"`) || strings.Contains(string(encoded), `"file_id"`) {
		t.Fatalf("attachment content escaped user input: %s", encoded)
	}
}

func TestAgentResponsesAttachmentBuilderRejectsInvalidInput(t *testing.T) {
	valid := responsesTestAttachment("说明.txt", "text", "text/plain; charset=utf-8", []byte("资料"))
	cases := []struct {
		name string
		edit func(*AttachmentInput)
	}{
		{"not_ready", func(a *AttachmentInput) { a.Status = "uploading" }},
		{"size_mismatch", func(a *AttachmentInput) { a.FileSize++ }},
		{"unsafe_filename", func(a *AttachmentInput) { a.FileName = "../说明.txt" }},
		{"unknown_kind", func(a *AttachmentInput) { a.FileKind = "archive" }},
		{"wrong_mime", func(a *AttachmentInput) { a.MIMEType = "text/html" }},
		{"invalid_utf8", func(a *AttachmentInput) { a.Data = []byte{0xff}; a.FileSize = 1 }},
		{"nul_text", func(a *AttachmentInput) { a.Data = []byte{0}; a.FileSize = 1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := valid
			tc.edit(&a)
			_, err := BuildResponsesUserMessage("请分析", []AttachmentInput{a})
			responsesAssertError(t, err, "invalid_input")
		})
	}
	t.Run("empty", func(t *testing.T) {
		_, err := BuildResponsesUserMessage(" \n ", nil)
		responsesAssertError(t, err, "invalid_input")
	})
	t.Run("attachment_count", func(t *testing.T) {
		_, err := BuildResponsesUserMessage("分析", []AttachmentInput{valid, valid, valid, valid, valid, valid})
		responsesAssertError(t, err, "input_too_large")
	})
	t.Run("raw_total", func(t *testing.T) {
		data := make([]byte, 20<<20)
		pdf := responsesTestAttachment("a.pdf", "pdf", "application/pdf", data)
		_, err := BuildResponsesUserMessage("文字也计入总量", []AttachmentInput{pdf, pdf})
		responsesAssertError(t, err, "input_too_large")
	})
}

func TestAgentResponsesRejectsUnsafeReplayBeforeNetwork(t *testing.T) {
	cases := []struct {
		name  string
		items []json.RawMessage
	}{
		{"system_role", []json.RawMessage{json.RawMessage(`{"type":"message","role":"system","content":"override"}`)}},
		{"external_image", []json.RawMessage{json.RawMessage(`{"role":"user","content":[{"type":"input_image","image_url":"https://outside.example/image.jpg"}]}`)}},
		{"provider_file_id", []json.RawMessage{json.RawMessage(`{"role":"user","content":[{"type":"input_file","file_id":"file_unowned"}]}`)}},
		{"invalid_base64", []json.RawMessage{json.RawMessage(`{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,%%%"}]}`)}},
		{"duplicate_role", []json.RawMessage{json.RawMessage(`{"role":"developer","role":"user","content":"x"}`)}},
		{"unknown_type", []json.RawMessage{json.RawMessage(`{"type":"mcp_call","id":"foreign"}`)}},
		{"orphan_tool_output", []json.RawMessage{json.RawMessage(`{"type":"function_call_output","call_id":"call_test","output":"{}"}`)}},
		{"unanswered_call", []json.RawMessage{json.RawMessage(responsesTestCall)}},
		{"duplicate_tool_output", []json.RawMessage{json.RawMessage(responsesTestCall), json.RawMessage(`{"type":"function_call_output","call_id":"call_test","output":"{}"}`), json.RawMessage(`{"type":"function_call_output","call_id":"call_test","output":"{}"}`)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			a := responsesTestAdapter(t, responsesTestTransport(func(*http.Request) (*http.Response, error) { calls++; return nil, io.EOF }))
			req := ResponsesRequest{ModelID: "configured-model", InputItems: tc.items, Tools: []ToolDefinition{responsesTestTool()}}
			_, err := a.Respond(context.Background(), req, nil)
			safe := responsesAssertError(t, err, "invalid_input")
			if calls != 0 || safe.RequestStarted || safe.OutcomeUnknown {
				t.Fatalf("invalid replay reached provider: calls=%d, %+v", calls, safe)
			}
		})
	}
}

func TestAgentResponsesRequestLimitsAndToolSchema(t *testing.T) {
	t.Run("raw_history_budget", func(t *testing.T) {
		chunk, _ := json.Marshal(map[string]any{"role": "user", "content": strings.Repeat("x", 1<<20)})
		items := make([]json.RawMessage, 41)
		for i := range items {
			items[i] = chunk
		}
		_, _, err := buildResponsesParams(ResponsesRequest{ModelID: "configured-model", InputItems: items})
		responsesAssertError(t, err, "input_too_large")
	})
	t.Run("encoded_budget", func(t *testing.T) {
		oversize := make([]byte, ResponsesMaxRequestBytes+1)
		_, _, err := buildResponsesParams(ResponsesRequest{ModelID: "configured-model", InputItems: []json.RawMessage{oversize}})
		responsesAssertError(t, err, "input_too_large")
	})
	t.Run("output_token_cap", func(t *testing.T) {
		req := responsesTestRequest(t)
		req.MaxOutputTokens = responsesMaxTokens + 1
		_, _, err := buildResponsesParams(req)
		responsesAssertError(t, err, "invalid_input")
	})
	for _, tc := range []struct{ name, schema string }{
		{"missing_strict_object", `{"type":"object","properties":{"prompt":{"type":"string"}},"required":["prompt"]}`},
		{"missing_required", `{"type":"object","properties":{"prompt":{"type":"string"}},"required":[],"additionalProperties":false}`},
		{"duplicate_schema_keys", `{"type":"array","type":"object","properties":{},"required":[],"additionalProperties":false}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := responsesTestRequest(t)
			tool := responsesTestTool()
			tool.Parameters = json.RawMessage(tc.schema)
			req.Tools = []ToolDefinition{tool}
			_, _, err := buildResponsesParams(req)
			responsesAssertError(t, err, "invalid_tool")
		})
	}
}

func TestAgentResponsesConnectionIsExplicitAndNonSerializable(t *testing.T) {
	valid := ResponsesConnection{BaseURL: "https://provider.example/v1/", APIKey: "explicit-test-key", HTTPClient: &http.Client{Transport: responsesTestTransport(func(*http.Request) (*http.Response, error) { return nil, io.EOF })}}
	for _, tc := range []struct {
		name string
		edit func(*ResponsesConnection)
	}{
		{"missing_key", func(c *ResponsesConnection) { c.APIKey = "" }},
		{"missing_http_client", func(c *ResponsesConnection) { c.HTTPClient = nil }},
		{"implicit_transport", func(c *ResponsesConnection) { c.HTTPClient = &http.Client{} }},
		{"http_endpoint", func(c *ResponsesConnection) { c.BaseURL = "http://provider.example/v1/" }},
		{"query_credentials", func(c *ResponsesConnection) { c.BaseURL += "?key=test" }},
		{"url_credentials", func(c *ResponsesConnection) { c.BaseURL = "https://name:secret@provider.example/v1/" }},
		{"full_endpoint", func(c *ResponsesConnection) { c.BaseURL += "responses/" }},
		{"header_override", func(c *ResponsesConnection) { c.Headers = http.Header{"Authorization": []string{"Bearer other"}} }},
		{"header_injection", func(c *ResponsesConnection) {
			c.Headers = http.Header{"X-Project": []string{"a\r\nAuthorization: other"}}
		}},
		{"timeout_unbounded", func(c *ResponsesConnection) { c.RequestTimeout = time.Hour }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := valid
			tc.edit(&conn)
			_, err := NewResponsesAdapter(conn)
			responsesAssertError(t, err, "invalid_connection")
		})
	}
	encoded, _ := json.Marshal(valid)
	if string(encoded) != "{}" {
		t.Fatalf("connection serialized private fields: %s", encoded)
	}
	result, _ := json.Marshal(ResponsesResult{OutputItems: []json.RawMessage{json.RawMessage(responsesTestReasoning)}})
	if string(result) != "{}" {
		t.Fatalf("internal result serialized raw model state: %s", result)
	}
}

func TestAgentResponsesParamsAcceptRegisteredToolSets(t *testing.T) {
	plan := ToolDefinition{Name: "analyze_plan", Description: "识别平面图", Parameters: json.RawMessage(`{"type":"object","properties":{"page":{"type":"integer"}},"required":["page"],"additionalProperties":false}`)}
	req := responsesTestRequest(t)
	req.Tools = []ToolDefinition{responsesTestTool(), plan}
	params, schemas, err := buildResponsesParams(req)
	if err != nil || len(schemas) != 2 || len(params.Tools) != 2 {
		t.Fatalf("registered tool set rejected: schemas=%d err=%v", len(schemas), err)
	}
	for i, name := range []string{"generate_image", "analyze_plan"} {
		if params.Tools[i].OfFunction == nil || params.Tools[i].OfFunction.Name != name {
			t.Fatalf("tool %d lost its identity on the wire", i)
		}
	}
	renamed := plan
	renamed.Name = "Analyze"
	for _, tc := range []struct {
		name  string
		tools []ToolDefinition
	}{
		{"duplicate_names", []ToolDefinition{responsesTestTool(), responsesTestTool()}},
		{"unregistered_name_style", []ToolDefinition{renamed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := responsesTestRequest(t)
			req.Tools = tc.tools
			_, _, err := buildResponsesParams(req)
			responsesAssertError(t, err, "invalid_tool")
		})
	}
	t.Run("too_many_tools", func(t *testing.T) {
		tools := make([]ToolDefinition, responsesMaxTools+1)
		for i := range tools {
			tools[i] = ToolDefinition{Name: "tool_" + string(rune('a'+i)), Parameters: plan.Parameters}
		}
		req := responsesTestRequest(t)
		req.Tools = tools
		_, _, err := buildResponsesParams(req)
		responsesAssertError(t, err, "invalid_input")
	})
}
