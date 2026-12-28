package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type responsesTestTransport func(*http.Request) (*http.Response, error)

func (f responsesTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type responsesTestBody struct {
	io.Reader
	closed atomic.Bool
}

func (b *responsesTestBody) Close() error { b.closed.Store(true); return nil }

func responsesTestAdapter(t *testing.T, rt http.RoundTripper) *ResponsesAdapter {
	t.Helper()
	a, err := NewResponsesAdapter(ResponsesConnection{
		BaseURL: "https://model.example.test/v1/", APIKey: "unit-test-explicit-key",
		HTTPClient: &http.Client{Transport: rt},
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func responsesTestRequest(t *testing.T) ResponsesRequest {
	t.Helper()
	item, err := BuildResponsesUserMessage("请根据资料生成设计建议", nil)
	if err != nil {
		t.Fatal(err)
	}
	return ResponsesRequest{ModelID: "model-alias-for-test", InputItems: []json.RawMessage{item}}
}

func responsesTestTool() ToolDefinition {
	return ToolDefinition{Name: "generate_image", Description: "生成效果图", Parameters: json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string"}},"required":["prompt"],"additionalProperties":false}`)}
}

const responsesTestUsage = `{"input_tokens":10,"input_tokens_details":{"cached_tokens":4},"output_tokens":5,"output_tokens_details":{"reasoning_tokens":3},"total_tokens":15}`
const responsesTestMessage = `{"id":"msg_test","type":"message","role":"assistant","status":"completed","phase":"final_answer","content":[{"type":"output_text","text":"完整答复","annotations":[]}]}`
const responsesTestReasoning = `{"id":"rs_test","type":"reasoning","summary":[],"encrypted_content":"opaque_encrypted_state","future_state":{"preserved":true}}`
const responsesTestCall = `{"id":"fc_test","type":"function_call","call_id":"call_test","name":"generate_image","arguments":"{\"prompt\":\"新中式别墅\"}","status":"completed"}`

func responsesTestEvent(event string) string { return "data: " + event + "\n\n" }

func responsesTestTerminal(status, output, usage string) string {
	usageField := ""
	if usage != "" {
		usageField = `,"usage":` + usage
	}
	return responsesTestEvent(fmt.Sprintf(`{"type":"response.%s","response":{"id":"resp_test","object":"response","status":"%s","model":"model-snapshot-2026-11-26","output":[%s]%s}}`, status, status, output, usageField))
}

func responsesTestReply(body io.ReadCloser, status int) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"text/event-stream; charset=utf-8"}}, Body: body, ContentLength: -1}
}

func responsesAssertError(t *testing.T, err error, code string) *ResponsesError {
	t.Helper()
	var safe *ResponsesError
	if !errors.As(err, &safe) || safe.Code != code {
		t.Fatalf("error = %#v, want safe code %q", err, code)
	}
	return safe
}

func TestAgentResponsesExplicitConnectionAndFinalText(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "ambient-secret-not-selected")
	t.Setenv("OPENAI_BASE_URL", "https://ambient.example.test/")
	t.Setenv("OPENAI_CUSTOM_HEADERS", `{"X-Ambient":"should-not-be-sent"}`)
	var captured map[string]any
	body := &responsesTestBody{Reader: strings.NewReader(
		responsesTestEvent(`{"type":"response.created","response":{"id":"resp_test","status":"in_progress"}}`) +
			"event: response.output_text.delta\ndata:{\n" +
			"data: \"type\":\"response.output_text.delta\",\"delta\":\"完整\"}\n\n" +
			responsesTestEvent(`{"type":"response.reasoning_text.delta","delta":"must not become visible"}`) +
			responsesTestEvent(`{"type":"response.function_call_arguments.delta","delta":"private arguments"}`) +
			responsesTestEvent(`{"type":"response.output_text.delta","delta":"答复"}`) +
			responsesTestTerminal("completed", responsesTestMessage, responsesTestUsage))}
	calls := 0
	a := responsesTestAdapter(t, responsesTestTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != "POST" || req.URL.String() != "https://model.example.test/v1/responses" ||
			req.Header.Get("Authorization") != "Bearer unit-test-explicit-key" || req.Header.Get("X-Ambient") != "" {
			t.Errorf("request did not use explicit configured origin/authentication")
		}
		if err := json.NewDecoder(req.Body).Decode(&captured); err != nil {
			t.Fatal(err)
		}
		return responsesTestReply(body, 200), nil
	}))
	var deltas []string
	result, err := a.Respond(context.Background(), responsesTestRequest(t), func(s string) error { deltas = append(deltas, s); return nil })
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "completed" || result.ResponseID != "resp_test" || result.Text != "完整答复" ||
		strings.Join(deltas, "") != "完整答复" || result.Usage.State != "valid" || result.Usage.CachedInputTokens != 4 ||
		result.Usage.OutputTokens != 5 || result.Usage.TotalTokens != 15 || calls != 1 || !body.closed.Load() {
		t.Fatalf("unexpected completed response: %+v; deltas=%v calls=%d closed=%v", result, deltas, calls, body.closed.Load())
	}
	if captured["model"] != "model-alias-for-test" || captured["store"] != false || captured["background"] != false ||
		captured["parallel_tool_calls"] != false || captured["stream"] != true || captured["truncation"] != "disabled" ||
		captured["previous_response_id"] != nil || captured["conversation"] != nil {
		t.Fatalf("stateless request contract violated: %v", captured)
	}
	include, _ := captured["include"].([]any)
	if len(include) != 1 || include[0] != "reasoning.encrypted_content" {
		t.Fatalf("include = %v", include)
	}
}

func TestAgentResponsesToolCallAndRawReplay(t *testing.T) {
	req := responsesTestRequest(t)
	req.Tools = []ToolDefinition{responsesTestTool()}
	requests := []map[string]json.RawMessage{}
	step := 0
	a := responsesTestAdapter(t, responsesTestTransport(func(httpReq *http.Request) (*http.Response, error) {
		var body map[string]json.RawMessage
		if err := json.NewDecoder(httpReq.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		requests = append(requests, body)
		step++
		output := responsesTestReasoning + "," + responsesTestCall
		if step == 2 {
			output = responsesTestMessage
		}
		return responsesTestReply(io.NopCloser(strings.NewReader(responsesTestTerminal("completed", output, responsesTestUsage))), 200), nil
	}))
	first, err := a.Respond(context.Background(), req, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.ToolCalls) != 1 || first.ToolCalls[0].CallID != "call_test" || first.ToolCalls[0].OutputItemID != "fc_test" || len(first.OutputItems) != 2 {
		t.Fatalf("tool result = %+v", first)
	}
	if !bytesJSONEqual(first.OutputItems[0], []byte(responsesTestReasoning)) || !bytesJSONEqual(first.OutputItems[1], []byte(responsesTestCall)) {
		t.Fatal("output replay lost encrypted reasoning or unknown fields")
	}
	toolOutput, err := BuildResponsesToolOutput(first.ToolCalls[0].CallID, json.RawMessage(`{"artifact_id":"art_owned","status":"completed"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.InputItems = append(req.InputItems, first.OutputItems...)
	req.InputItems = append(req.InputItems, toolOutput)
	if _, err = a.Respond(context.Background(), req, nil); err != nil {
		t.Fatal(err)
	}
	var replay []json.RawMessage
	if err := json.Unmarshal(requests[1]["input"], &replay); err != nil {
		t.Fatal(err)
	}
	if len(replay) != 4 || !bytesJSONEqual(replay[1], []byte(responsesTestReasoning)) || !bytesJSONEqual(replay[2], []byte(responsesTestCall)) || !bytesJSONEqual(replay[3], toolOutput) {
		t.Fatalf("replayed history did not preserve its ordered items: %s", requests[1]["input"])
	}
}

func bytesJSONEqual(a, b []byte) bool {
	var av, bv any
	if json.Unmarshal(a, &av) != nil || json.Unmarshal(b, &bv) != nil {
		return false
	}
	aa, _ := json.Marshal(av)
	bb, _ := json.Marshal(bv)
	return string(aa) == string(bb)
}

func TestAgentResponsesRequiresValidTerminal(t *testing.T) {
	cases := []struct{ name, stream, code string }{
		{"eof", responsesTestEvent(`{"type":"response.output_text.delta","delta":"partial"}`), "protocol_error"},
		{"done_without_completed", "data: [DONE]\n\n", "protocol_error"},
		{"malformed_json", "data: {\"type\":\n\n", "protocol_error"},
		{"failed", responsesTestTerminal("failed", responsesTestCall, responsesTestUsage), "provider_error"},
		{"incomplete", responsesTestTerminal("incomplete", responsesTestCall, responsesTestUsage), "incomplete"},
		{"typed_error", responsesTestEvent(`{"type":"error","code":"secret-provider-code","message":"secret-provider-message"}`), "provider_error"},
		{"error_object", responsesTestEvent(`{"error":{"message":"secret-provider-message"}}`), "protocol_error"},
		{"missing_response", responsesTestEvent(`{"type":"response.completed"}`), "protocol_error"},
		{"mismatched_status", responsesTestEvent(`{"type":"response.completed","response":{"id":"resp_test","status":"failed","output":[]}}`), "protocol_error"},
		{"mismatched_id", responsesTestEvent(`{"type":"response.created","response":{"id":"resp_other"}}`) + responsesTestTerminal("completed", responsesTestMessage, responsesTestUsage), "protocol_error"},
		{"overlong_id", strings.ReplaceAll(responsesTestTerminal("completed", responsesTestMessage, responsesTestUsage), "resp_test", strings.Repeat("r", 129)), "protocol_error"},
		{"empty_output", responsesTestTerminal("completed", "", responsesTestUsage), "protocol_error"},
		{"unfinished_tool", responsesTestTerminal("completed", strings.ReplaceAll(responsesTestCall, `"status":"completed"`, `"status":"incomplete"`), responsesTestUsage), "invalid_tool"},
		{"unknown_tool", responsesTestTerminal("completed", strings.ReplaceAll(responsesTestCall, "generate_image", "run_shell"), responsesTestUsage), "invalid_tool"},
		{"duplicate_calls", responsesTestTerminal("completed", responsesTestCall+","+strings.ReplaceAll(responsesTestCall, "fc_test", "fc_other"), responsesTestUsage), "invalid_tool"},
		{"duplicate_arguments", responsesTestTerminal("completed", strings.ReplaceAll(responsesTestCall, `\"prompt\":\"新中式别墅\"`, `\"prompt\":\"a\",\"prompt\":\"b\"`), responsesTestUsage), "invalid_tool"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := &responsesTestBody{Reader: strings.NewReader(tc.stream)}
			a := responsesTestAdapter(t, responsesTestTransport(func(*http.Request) (*http.Response, error) { return responsesTestReply(body, 200), nil }))
			req := responsesTestRequest(t)
			req.Tools = []ToolDefinition{responsesTestTool()}
			result, err := a.Respond(context.Background(), req, nil)
			responsesAssertError(t, err, tc.code)
			if len(result.ToolCalls) != 0 || len(result.OutputItems) != 0 || !body.closed.Load() || strings.Contains(err.Error(), "secret-provider") {
				t.Fatalf("failure exposed executable/private state: %+v, error=%v", result, err)
			}
			if tc.name == "failed" || tc.name == "incomplete" {
				if result.Usage.State != "valid" || result.Usage.InputTokens != 10 {
					t.Fatalf("failure discarded accounting usage: %+v", result)
				}
			}
		})
	}
}

func TestAgentResponsesHTTPErrorDoesNotRetryOrExposeProvider(t *testing.T) {
	for _, status := range []int{400, 401, 429, 500, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			calls := 0
			body := &responsesTestBody{Reader: strings.NewReader(`{"error":{"message":"secret-provider-body","code":"secret-db-password"}}`)}
			a := responsesTestAdapter(t, responsesTestTransport(func(*http.Request) (*http.Response, error) {
				calls++
				resp := responsesTestReply(body, status)
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}))
			_, err := a.Respond(context.Background(), responsesTestRequest(t), nil)
			code := "provider_error"
			if status == 429 {
				code = "rate_limited"
			}
			safe := responsesAssertError(t, err, code)
			encoded, _ := json.Marshal(safe)
			if calls != 1 || !body.closed.Load() || !safe.RequestStarted || safe.HTTPStatus != status || safe.Retryable != (status == 429) ||
				safe.OutcomeUnknown != (status >= 500) || strings.Contains(string(encoded), "secret") || strings.Contains(fmt.Sprintf("%+v", safe), "secret") {
				t.Fatalf("unsafe HTTP outcome: %+v calls=%d encoded=%s", safe, calls, encoded)
			}
		})
	}
}

func TestAgentResponsesCancellationAndCallbackFailure(t *testing.T) {
	t.Run("cancel_before_request", func(t *testing.T) {
		calls := 0
		a := responsesTestAdapter(t, responsesTestTransport(func(*http.Request) (*http.Response, error) { calls++; return nil, errors.New("should not run") }))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := a.Respond(ctx, responsesTestRequest(t), nil)
		safe := responsesAssertError(t, err, "cancelled")
		if calls != 0 || safe.RequestStarted || safe.OutcomeUnknown || !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled before dispatch: %+v calls=%d", safe, calls)
		}
	})
	t.Run("cancel_open_stream", func(t *testing.T) {
		reader, writer := io.Pipe()
		defer writer.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		a := responsesTestAdapter(t, responsesTestTransport(func(*http.Request) (*http.Response, error) { return responsesTestReply(reader, 200), nil }))
		written := make(chan error, 1)
		go func() {
			_, err := io.WriteString(writer, responsesTestEvent(`{"type":"response.output_text.delta","delta":"partial"}`))
			written <- err
		}()
		result, err := a.Respond(ctx, responsesTestRequest(t), func(string) error { cancel(); return nil })
		responsesAssertError(t, err, "cancelled")
		if !errors.Is(err, context.Canceled) || result.Status != "cancelled" || len(result.ToolCalls) != 0 {
			t.Fatalf("cancellation outcome = %+v, %v", result, err)
		}
		if err := <-written; err != nil {
			t.Fatal(err)
		}
	})
	t.Run("timeout_open_stream", func(t *testing.T) {
		reader, writer := io.Pipe()
		defer writer.Close()
		a := responsesTestAdapter(t, responsesTestTransport(func(*http.Request) (*http.Response, error) { return responsesTestReply(reader, 200), nil }))
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		_, err := a.Respond(ctx, responsesTestRequest(t), nil)
		safe := responsesAssertError(t, err, "timeout")
		if !errors.Is(err, context.DeadlineExceeded) || !safe.OutcomeUnknown || safe.Retryable {
			t.Fatalf("timeout outcome = %+v", safe)
		}
	})
	t.Run("callback_failure", func(t *testing.T) {
		body := &responsesTestBody{Reader: strings.NewReader(responsesTestEvent(`{"type":"response.output_text.delta","delta":"partial"}`))}
		a := responsesTestAdapter(t, responsesTestTransport(func(*http.Request) (*http.Response, error) { return responsesTestReply(body, 200), nil }))
		_, err := a.Respond(context.Background(), responsesTestRequest(t), func(string) error { return errors.New("private database failure") })
		safe := responsesAssertError(t, err, "callback_failed")
		if !body.closed.Load() || !safe.OutcomeUnknown || safe.Retryable || strings.Contains(err.Error(), "private") {
			t.Fatalf("callback failure = %+v", safe)
		}
	})
}

func TestAgentResponsesOutputLimits(t *testing.T) {
	cases := []struct{ name, body string }{
		{"stream_bytes", ":" + strings.Repeat("x", ResponsesMaxStreamBytes) + "\n\n"},
		{"text_delta", responsesTestEvent(`{"type":"response.output_text.delta","delta":"` + strings.Repeat("x", ResponsesMaxTextBytes+1) + `"}`)},
		{"final_text", responsesTestTerminal("completed", strings.ReplaceAll(responsesTestMessage, "完整答复", strings.Repeat("x", ResponsesMaxTextBytes+1)), responsesTestUsage)},
		{"raw_context", responsesTestTerminal("completed", strings.ReplaceAll(responsesTestReasoning, "opaque_encrypted_state", strings.Repeat("x", ResponsesMaxOutputBytes)), responsesTestUsage)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := &responsesTestBody{Reader: strings.NewReader(tc.body)}
			a := responsesTestAdapter(t, responsesTestTransport(func(*http.Request) (*http.Response, error) { return responsesTestReply(body, 200), nil }))
			result, err := a.Respond(context.Background(), responsesTestRequest(t), nil)
			responsesAssertError(t, err, "output_too_large")
			if !body.closed.Load() || len(result.ToolCalls) != 0 || len(result.OutputItems) != 0 {
				t.Fatalf("oversized response retained state: %+v", result)
			}
		})
	}
}

// A closing request offers no tools. Some models still emit a function_call
// after the text; nothing could execute it, so the streamed text is the answer
// and the call is dropped rather than failing a run that already finished.
func TestAgentResponsesIgnoresToolCallWhenNoToolsOffered(t *testing.T) {
	body := &responsesTestBody{Reader: strings.NewReader(
		responsesTestEvent(`{"type":"response.created","response":{"id":"resp_test","status":"in_progress"}}`) +
			responsesTestEvent(`{"type":"response.output_text.delta","delta":"已生成三层彩平"}`) +
			responsesTestTerminal("completed", responsesTestMessage+","+responsesTestCall, responsesTestUsage))}
	a := responsesTestAdapter(t, responsesTestTransport(func(*http.Request) (*http.Response, error) {
		return responsesTestReply(body, 200), nil
	}))
	req := responsesTestRequest(t) // no Tools: schemas stay empty
	result, err := a.Respond(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("closing request with a stray call: %v", err)
	}
	if result.Text != "完整答复" || len(result.ToolCalls) != 0 {
		t.Fatalf("text=%q calls=%d", result.Text, len(result.ToolCalls))
	}
	for _, item := range result.OutputItems {
		if strings.Contains(string(item), "function_call") {
			t.Fatalf("dropped call leaked into replay: %s", item)
		}
	}
}

// Gateways may omit encrypted reasoning state on a final answer. Dropping the
// item only weakens a future replay, so the answer must survive it.
func TestAgentResponsesDropsReasoningWithoutEncryptedState(t *testing.T) {
	stripped := strings.ReplaceAll(responsesTestReasoning, "opaque_encrypted_state", "")
	body := &responsesTestBody{Reader: strings.NewReader(
		responsesTestEvent(`{"type":"response.created","response":{"id":"resp_test","status":"in_progress"}}`) +
			responsesTestEvent(`{"type":"response.output_text.delta","delta":"三层彩平已生成"}`) +
			responsesTestTerminal("completed", stripped+","+responsesTestMessage, responsesTestUsage))}
	a := responsesTestAdapter(t, responsesTestTransport(func(*http.Request) (*http.Response, error) {
		return responsesTestReply(body, 200), nil
	}))
	req := responsesTestRequest(t)
	req.Tools = []ToolDefinition{responsesTestTool()}
	result, err := a.Respond(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("reasoning without state must not fail the run: %v", err)
	}
	if result.Text != "完整答复" {
		t.Fatalf("text=%q", result.Text)
	}
	for _, item := range result.OutputItems {
		if strings.Contains(string(item), "rs_test") {
			t.Fatalf("stateless reasoning leaked into replay: %s", item)
		}
	}
}

func TestAgentHomePolicyWireReasoningOnlyWhenConfigured(t *testing.T) {
	for _, effort := range []string{"", "high"} {
		req := responsesTestRequest(t)
		req.ReasoningEffort = effort
		a := responsesTestAdapter(t, responsesTestTransport(func(r *http.Request) (*http.Response, error) {
			var body map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if effort == "" {
				if _, ok := body["reasoning"]; ok {
					t.Fatal("old checkpoint changed request")
				}
			} else if !bytesJSONEqual(body["reasoning"], []byte(`{"effort":"high"}`)) {
				t.Fatalf("missing configured effort: %s", body["reasoning"])
			}
			return responsesTestReply(io.NopCloser(strings.NewReader(responsesTestTerminal("completed", responsesTestMessage, responsesTestUsage))), 200), nil
		}))
		if _, err := a.Respond(context.Background(), req, nil); err != nil {
			t.Fatal(err)
		}
	}
}

// Synthetic V1 checkpoint built from b4535617's fixture, original JSON structs,
// AAD and Seal path in an isolated harness. It was not serialized with the new
// ModelSelection, and contains no credentials or customer data.
func TestAgentHomePolicyOldCheckpointExecutesWithoutReasoningOverride(t *testing.T) {
	data, err := os.ReadFile("testdata/home-policy-b4535617-extracted.json")
	if err != nil {
		t.Fatal(err)
	}
	f := newProcessorTestFixture(t, nil)
	f.repo.record.Run.ContextCiphertext = strings.TrimSpace(string(data))
	state := f.state(t)
	if state.Selection.ReasoningEffort != "" || state.Selection.Catalog.ReasoningEffort != "" || state.Selection.Catalog.ReasoningEffortsJSON != "" {
		t.Fatal("old fixture acquired settings")
	}
	calls := 0
	f.p.ResponderFactory = func(ResponsesConnection) (RunResponder, error) {
		return responsesTestAdapter(t, responsesTestTransport(func(r *http.Request) (*http.Response, error) {
			var body map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if _, ok := body["reasoning"]; ok || string(body["model"]) != `"fixture-model"` {
				t.Fatalf("changed legacy wire request: model=%s reasoning=%s", body["model"], body["reasoning"])
			}
			calls++
			return responsesTestReply(io.NopCloser(strings.NewReader(responsesTestTerminal("completed", responsesTestMessage, responsesTestUsage))), 200), nil
		})), nil
	}
	f.run(t)
	record, _, _ := f.repo.snapshot()
	if calls != 1 || record.Run.Status != "completed" {
		t.Fatalf("legacy job did not finish: calls=%d status=%s", calls, record.Run.Status)
	}
}
