package agent

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestAgentResponsesUsageStates(t *testing.T) {
	cases := []struct{ name, usage, state string }{
		{"valid", responsesTestUsage, "valid"},
		{"missing", "", "missing"},
		{"null", "null", "missing"},
		{"real_zero", `{"input_tokens":0,"input_tokens_details":{"cached_tokens":0},"output_tokens":0,"total_tokens":0}`, "valid"},
		{"negative", `{"input_tokens":-1,"input_tokens_details":{"cached_tokens":0},"output_tokens":5,"total_tokens":4}`, "invalid"},
		{"cache_exceeds_input", `{"input_tokens":1,"input_tokens_details":{"cached_tokens":2},"output_tokens":5,"total_tokens":6}`, "invalid"},
		{"wrong_total", `{"input_tokens":1,"input_tokens_details":{"cached_tokens":0},"output_tokens":5,"total_tokens":5}`, "invalid"},
		{"missing_cache_count", `{"input_tokens":1,"output_tokens":5,"total_tokens":6}`, "invalid"},
		{"fractional", `{"input_tokens":1.5,"input_tokens_details":{"cached_tokens":0},"output_tokens":5,"total_tokens":6.5}`, "invalid"},
		{"string_count", `{"input_tokens":"1","input_tokens_details":{"cached_tokens":0},"output_tokens":5,"total_tokens":6}`, "invalid"},
		{"overflow_total", `{"input_tokens":18446744073709551615,"input_tokens_details":{"cached_tokens":0},"output_tokens":1,"total_tokens":0}`, "invalid"},
		{"over_uint64", `{"input_tokens":18446744073709551616,"input_tokens_details":{"cached_tokens":0},"output_tokens":1,"total_tokens":0}`, "invalid"},
		{"reasoning_exceeds_output", `{"input_tokens":1,"input_tokens_details":{"cached_tokens":0},"output_tokens":5,"output_tokens_details":{"reasoning_tokens":6},"total_tokens":6}`, "invalid"},
		{"duplicate_usage_count", `{"input_tokens":1,"input_tokens":2,"input_tokens_details":{"cached_tokens":0},"output_tokens":5,"total_tokens":7}`, "invalid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := responsesTestAdapter(t, responsesTestTransport(func(*http.Request) (*http.Response, error) {
				return responsesTestReply(io.NopCloser(strings.NewReader(responsesTestTerminal("completed", responsesTestMessage, tc.usage))), 200), nil
			}))
			result, err := a.Respond(context.Background(), responsesTestRequest(t), nil)
			if result.Usage.State != tc.state {
				t.Fatalf("usage state = %s, want %s; err=%v", result.Usage.State, tc.state, err)
			}
			if tc.state == "invalid" {
				responsesAssertError(t, err, "usage_invalid")
				if len(result.ToolCalls) != 0 || len(result.OutputItems) != 0 {
					t.Fatal("invalid usage returned executable context")
				}
			} else if err != nil || result.Text != "完整答复" {
				t.Fatalf("valid/missing usage blocked successful text: %+v, %v", result, err)
			}
		})
	}
}
