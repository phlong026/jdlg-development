package agent

import (
	"encoding/json"
	"log"
	"math"
	"strconv"
	"strings"

	"github.com/openai/openai-go/v3/responses"
)

func responsesCompleted(result *ResponsesResult, resp responses.Response, schemas map[string]responsesToolSchema) *ResponsesError {
	bad := func(code string) *ResponsesError { return &ResponsesError{Code: code} }
	if len(resp.Output) > responsesMaxOutputItems {
		return bad("output_too_large")
	}
	items := make([]json.RawMessage, 0, len(resp.Output))
	calls := make([]ToolCall, 0)
	seenCalls, seenItems := make(map[string]bool), make(map[string]bool)
	var text strings.Builder
	total := 0
	refused := false
	for _, item := range resp.Output {
		raw := item.RawJSON()
		if len(raw) > ResponsesMaxOutputBytes-total {
			return bad("output_too_large")
		}
		total += len(raw)
		if _, err := responsesJSONObject([]byte(raw), ResponsesMaxOutputBytes); err != nil ||
			!responsesSafeID(item.ID) || seenItems[item.ID] {
			log.Printf("[甲第助手] 输出 item 结构不合法 type=%s id=%q dup=%v", item.Type, item.ID, seenItems[item.ID])
			return bad("protocol_error")
		}
		seenItems[item.ID] = true
		switch item.Type {
		case "message":
			if item.Role != "assistant" || item.Status != "completed" || len(item.Content) == 0 {
				log.Printf("[甲第助手] message item 不合法 role=%q status=%q content=%d", item.Role, item.Status, len(item.Content))
				return bad("protocol_error")
			}
			for _, content := range item.Content {
				var value string
				switch content.Type {
				case "output_text":
					if !content.JSON.Text.Valid() {
						return bad("protocol_error")
					}
					value = content.Text
				case "refusal":
					if !content.JSON.Refusal.Valid() {
						return bad("protocol_error")
					}
					value, refused = content.Refusal, true
				default:
					return bad("protocol_error")
				}
				if len(value) > ResponsesMaxTextBytes-text.Len() {
					return bad("output_too_large")
				}
				text.WriteString(value)
			}
		case "reasoning":
			// Encrypted state is opaque. Preserve it exactly, never send it to
			// the text callback or reconstruct it from a reasoning summary.
			// Some gateways omit encrypted_content on a final answer; dropping
			// that item only weakens a future replay's reasoning chain, while
			// failing here would discard a run whose text already streamed.
			if item.EncryptedContent == "" {
				log.Printf("[甲第助手] reasoning item 缺少加密内容，跳过该块 id=%q", item.ID)
				continue
			}
		case "function_call":
			call := item.AsFunctionCall()
			schema, known := schemas[call.Name]
			// A closing request offers no tools, yet a model may still emit a
			// call out of habit. Nothing could execute it and the answer is the
			// text it already streamed, so the call is dropped instead of
			// failing a run that has otherwise finished. A call for an unknown
			// tool while tools are offered stays a protocol violation.
			if len(schemas) == 0 {
				continue
			}
			if !known || !responsesSafeID(call.CallID) || seenCalls[call.CallID] || call.Async || call.Namespace != "" ||
				(call.Caller.Type != "" && call.Caller.Type != "direct") ||
				(call.Status != "" && call.Status != responses.ResponseFunctionToolCallStatusCompleted) ||
				!responsesValidArguments(call.Arguments, schema) {
				return bad("invalid_tool")
			}
			if len(calls) >= responsesMaxToolCalls {
				return bad("output_too_large")
			}
			seenCalls[call.CallID] = true
			calls = append(calls, ToolCall{CallID: call.CallID, Name: call.Name, OutputItemID: item.ID, Arguments: json.RawMessage(call.Arguments)})
		default:
			// A03 enables no hosted tools, code execution or extra tool loading.
			return bad("invalid_tool")
		}
		items = append(items, json.RawMessage(raw))
	}
	if refused && len(calls) > 0 {
		return bad("invalid_tool")
	}
	result.OutputItems, result.ToolCalls, result.Text, result.Refused = items, calls, text.String(), refused
	return nil
}

func responsesUsage(resp responses.Response) ResponsesUsage {
	result := ResponsesUsage{State: "missing"}
	var body map[string]json.RawMessage
	if json.Unmarshal([]byte(resp.RawJSON()), &body) != nil {
		result.State = "invalid"
		return result
	}
	raw, present := body["usage"]
	if !present || string(raw) == "null" {
		return result
	}
	result.State = "invalid"
	usage, err := responsesJSONObject(raw, 16<<10)
	if err != nil {
		return result
	}
	input, inputOK := responsesUsageCount(usage["input_tokens"])
	output, outputOK := responsesUsageCount(usage["output_tokens"])
	total, totalOK := responsesUsageCount(usage["total_tokens"])
	details, detailsOK := usage["input_tokens_details"].(map[string]any)
	cached, cachedOK := responsesUsageCount(details["cached_tokens"])
	if !inputOK || !outputOK || !totalOK || !detailsOK || !cachedOK || cached > input ||
		input > math.MaxUint64-output || total != input+output {
		return result
	}
	if details, ok := usage["output_tokens_details"].(map[string]any); ok {
		if raw, present := details["reasoning_tokens"]; present {
			reasoning, ok := responsesUsageCount(raw)
			if !ok || reasoning > output {
				return result
			}
		}
	}
	return ResponsesUsage{State: "valid", InputTokens: input, CachedInputTokens: cached, OutputTokens: output, TotalTokens: total}
}

func responsesUsageCount(value any) (uint64, bool) {
	num, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	count, err := strconv.ParseUint(string(num), 10, 64)
	return count, err == nil
}

// responsesDiagSnippet bounds a raw event for the protocol-rejection log.
func responsesDiagSnippet(raw []byte) string {
	if len(raw) == 0 {
		return `""`
	}
	text := string(raw)
	if len(text) > 300 {
		text = text[:300]
	}
	return strconv.Quote(text)
}
