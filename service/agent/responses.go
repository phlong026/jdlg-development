package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/responses"
)

const (
	ResponsesMaxAttachments   = 5
	ResponsesMaxRawInputBytes = 40 << 20
	ResponsesMaxRequestBytes  = 64 << 20
	ResponsesMaxStreamBytes   = 8 << 20
	ResponsesMaxEventBytes    = 5 << 20
	ResponsesMaxOutputBytes   = 4 << 20
	ResponsesMaxTextBytes     = 256 << 10
	// Tool-produced images travel under their own budget: per request at most
	// ResponsesMaxInternalImages images and ResponsesMaxInternalBytes in total.
	ResponsesMaxInternalImages = 20
	ResponsesMaxInternalBytes  = 24 << 20
	responsesMaxToolBytes      = 64 << 10
	responsesMaxInputItems     = 256
	responsesMaxOutputItems    = 128
	responsesMaxToolCalls      = 3
	responsesMaxTools          = 16
	responsesDefaultTimeout    = 120 * time.Second
	responsesMaxTimeout        = 5 * time.Minute
	responsesDefaultTokens     = 4096
	responsesMaxTokens         = 32768
	responsesMaxInstructions   = 32 << 10
)

// ResponsesConnection contains server-resolved credentials, never client input.
// HTTPClient must be supplied by the provider resolver with its network policy.
type ResponsesConnection struct {
	BaseURL        string        `json:"-"`
	APIKey         string        `json:"-"`
	Headers        http.Header   `json:"-"`
	HTTPClient     *http.Client  `json:"-"`
	RequestTimeout time.Duration `json:"-"`
}

// ResponsesRequest is an internal request. InputItems must come from the builders
// below or from an earlier successful ResponsesResult, not an HTTP request body.
type ResponsesRequest struct {
	ModelID      string            `json:"-"`
	Instructions string            `json:"-"`
	InputItems   []json.RawMessage `json:"-"`
	Tools        []ToolDefinition  `json:"-"`
	// HistorySchemas validate earlier calls after their tools cease to be offered.
	HistorySchemas  map[string]responsesToolSchema `json:"-"`
	MaxOutputTokens int64                          `json:"-"`
	IntentFormat    bool                           `json:"-"`
	// OutputSchema asks for strict JSON output shaped by it. Such a request
	// carries no tools and never streams to the user.
	OutputSchema json.RawMessage `json:"-"`
	SchemaName   string          `json:"-"`
	// InternalImages counts the image parts expanded from tool-produced files
	// in InputItems. They sit outside the five-upload limit but inside the
	// internal image budget.
	InternalImages int `json:"-"`
}

// ToolDefinition declares a server-owned schema. The adapter never executes it.
type ToolDefinition struct {
	Name        string          `json:"-"`
	Description string          `json:"-"`
	Parameters  json.RawMessage `json:"-"`
}

type ToolCall struct {
	CallID       string          `json:"-"`
	Name         string          `json:"-"`
	OutputItemID string          `json:"-"`
	Arguments    json.RawMessage `json:"-"`
}

type ResponsesUsage struct {
	State             string `json:"state"` // valid, missing, invalid
	InputTokens       uint64 `json:"input_tokens"`
	CachedInputTokens uint64 `json:"cached_input_tokens"`
	OutputTokens      uint64 `json:"output_tokens"`
	TotalTokens       uint64 `json:"total_tokens"`
}

// ResponsesResult is internal execution context, not a frontend DTO. In
// particular OutputItems may contain encrypted reasoning and tool arguments.
type ResponsesResult struct {
	ResponseID  string            `json:"-"`
	Text        string            `json:"-"`
	OutputItems []json.RawMessage `json:"-"`
	ToolCalls   []ToolCall        `json:"-"`
	Usage       ResponsesUsage    `json:"-"`
	Status      string            `json:"-"`
	Refused     bool              `json:"-"`
}

// ResponsesError deliberately has no provider error/cause field. Logging or
// serializing it cannot disclose response bodies, headers or credentials.
// Retryable means a known rejection can be retried. An unknown outcome must be
// reconciled by the Run processor instead of automatically starting a new call.
type ResponsesError struct {
	Code           string `json:"code"`
	HTTPStatus     int    `json:"http_status,omitempty"`
	RequestStarted bool   `json:"request_started"`
	OutcomeUnknown bool   `json:"outcome_unknown"`
	Retryable      bool   `json:"retryable"`
}

func (e *ResponsesError) Error() string {
	switch e.Code {
	case "invalid_connection":
		return "模型连接配置不可用"
	case "invalid_input", "invalid_tool":
		return "模型请求参数不符合要求"
	case "input_too_large":
		return "输入内容超过允许大小"
	case "output_too_large":
		return "模型输出超过允许大小"
	case "cancelled":
		return "模型请求已取消"
	case "timeout":
		return "模型请求超时"
	case "rate_limited":
		return "模型服务繁忙，请稍后重试"
	case "incomplete":
		return "模型未能完整完成请求"
	case "usage_invalid":
		return "模型用量信息异常"
	case "callback_failed":
		return "模型输出处理失败"
	case "protocol_error":
		return "模型服务返回了无效响应"
	default:
		return "模型服务暂不可用"
	}
}

func (e *ResponsesError) Is(target error) bool {
	return (e.Code == "cancelled" && target == context.Canceled) ||
		(e.Code == "timeout" && target == context.DeadlineExceeded)
}

type ResponsesAdapter struct{ connection ResponsesConnection }

func NewResponsesAdapter(conn ResponsesConnection) (*ResponsesAdapter, error) {
	u, err := url.Parse(conn.BaseURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" ||
		!strings.HasSuffix(u.Path, "/") || strings.HasSuffix(strings.TrimSuffix(u.Path, "/"), "/responses") ||
		conn.HTTPClient == nil || conn.HTTPClient.Transport == nil || conn.HTTPClient.Jar != nil ||
		!responsesSafeValue(conn.APIKey, 8192) || strings.TrimSpace(conn.APIKey) == "" {
		return nil, &ResponsesError{Code: "invalid_connection"}
	}
	if conn.RequestTimeout == 0 {
		conn.RequestTimeout = responsesDefaultTimeout
	}
	if conn.RequestTimeout <= 0 || conn.RequestTimeout > responsesMaxTimeout || len(conn.Headers) > 16 {
		return nil, &ResponsesError{Code: "invalid_connection"}
	}
	conn.Headers = conn.Headers.Clone()
	for name, values := range conn.Headers {
		// Network/authentication and framing are controlled by the adapter/client.
		switch strings.ToLower(name) {
		case "authorization", "proxy-authorization", "cookie", "host", "content-length", "content-type", "transfer-encoding", "connection", "accept", "accept-encoding":
			return nil, &ResponsesError{Code: "invalid_connection"}
		}
		if !responsesHeaderName(name) || len(values) != 1 || !responsesSafeValue(values[0], 2048) {
			return nil, &ResponsesError{Code: "invalid_connection"}
		}
	}
	client := *conn.HTTPClient
	// Never follow even a same-origin redirect for a potentially billable POST.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	conn.HTTPClient = &client
	return &ResponsesAdapter{connection: conn}, nil
}

func responsesSafeValue(value string, limit int) bool {
	if len(value) > limit || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if r < 32 || r == 127 {
			return false
		}
	}
	return true
}

func responsesHeaderName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for _, c := range name {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.ContainsRune("!#$%&'*+-.^_`|~", c)) {
			return false
		}
	}
	return true
}

// Respond runs exactly one Responses request. A non-nil result on error contains
// only accounting/diagnostic state and possibly partial visible text. ToolCalls
// are exposed only after a validated completed terminal response.
func (a *ResponsesAdapter) Respond(ctx context.Context, req ResponsesRequest, onTextDelta func(string) error) (*ResponsesResult, error) {
	result := &ResponsesResult{Status: "failed", Usage: ResponsesUsage{State: "missing"}}
	state := &responsesRequestState{}
	fail := func(code string) (*ResponsesResult, error) {
		result.ToolCalls, result.OutputItems = nil, nil
		if code == "cancelled" {
			result.Status = "cancelled"
		}
		// A protocol rejection means our contract and the gateway disagree;
		// without the triggering event this is undiagnosable from events alone.
		if code == "protocol_error" || code == "invalid_tool" || code == "usage_invalid" {
			log.Printf("[甲第助手] 网关协议拒绝 code=%s http=%d last_event=%q last_raw=%s",
				code, state.httpStatus, state.lastEventType, responsesDiagSnippet(state.lastEventRaw))
		}
		return result, state.safeError(code)
	}
	if a == nil || a.connection.HTTPClient == nil {
		return fail("invalid_connection")
	}
	if ctx == nil {
		return fail("invalid_input")
	}
	ctx, cancel := context.WithTimeout(ctx, a.connection.RequestTimeout)
	defer cancel()
	if ctx.Err() != nil {
		return fail(responsesContextCode(ctx.Err()))
	}
	params, schemas, err := buildResponsesParams(req)
	if err != nil {
		return result, err
	}
	client := *a.connection.HTTPClient
	client.Transport = &responsesTransport{next: client.Transport, state: state}
	opts := []option.RequestOption{
		option.WithBaseURL(a.connection.BaseURL), option.WithAPIKey(a.connection.APIKey),
		option.WithHTTPClient(&client), option.WithMaxRetries(0),
		option.WithRequestTimeout(a.connection.RequestTimeout),
	}
	for name, values := range a.connection.Headers {
		opts = append(opts, option.WithHeader(name, values[0]))
	}
	// Unlike openai.NewClient, this constructor does not read OPENAI_* defaults.
	svc := responses.NewResponseService(opts...)
	stream := svc.NewStreaming(ctx, params)
	defer stream.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = stream.Close() })
	defer stopClose()
	var text strings.Builder
	for stream.Next() {
		if ctx.Err() != nil {
			return fail(responsesContextCode(ctx.Err()))
		}
		event := stream.Current()
		state.lastEventType = event.Type
		state.lastEventRaw = []byte(event.RawJSON())
		if len(state.lastEventRaw) > 400 {
			state.lastEventRaw = state.lastEventRaw[:400]
		}
		if len(event.RawJSON()) > ResponsesMaxEventBytes {
			return fail("output_too_large")
		}
		if !utf8.ValidString(event.RawJSON()) {
			return fail("protocol_error")
		}
		if !event.JSON.Type.Valid() || event.Type == "" {
			return fail("protocol_error")
		}
		switch event.Type {
		case "response.created", "response.in_progress":
			if event.Response.ID != "" {
				if !responsesSafeResponseID(event.Response.ID) || (result.ResponseID != "" && event.Response.ID != result.ResponseID) {
					return fail("protocol_error")
				}
				result.ResponseID = event.Response.ID
				state.accepted = true
			}
		case "response.output_text.delta":
			if !event.JSON.Delta.Valid() || !utf8.ValidString(event.Delta) {
				return fail("protocol_error")
			}
			state.accepted = true
			if len(event.Delta) > ResponsesMaxTextBytes-text.Len() {
				return fail("output_too_large")
			}
			text.WriteString(event.Delta)
			result.Text = text.String()
			if onTextDelta != nil && event.Delta != "" {
				if err := onTextDelta(event.Delta); err != nil {
					if ctx.Err() != nil {
						return fail(responsesContextCode(ctx.Err()))
					}
					return fail("callback_failed")
				}
			}
		case "response.completed", "response.failed", "response.incomplete":
			resp := event.Response
			if !event.JSON.Response.Valid() || !responsesSafeResponseID(resp.ID) || !resp.JSON.Status.Valid() ||
				(result.ResponseID != "" && result.ResponseID != resp.ID) || event.Type != "response."+string(resp.Status) {
				return fail("protocol_error")
			}
			state.accepted = true
			state.terminal = true
			result.ResponseID, result.Status = resp.ID, string(resp.Status)
			result.Usage = responsesUsage(resp)
			if event.Type != "response.completed" {
				if event.Type == "response.incomplete" {
					return fail("incomplete")
				}
				return fail("provider_error")
			}
			// Providers may resolve a configured model alias to a dated snapshot.
			if !resp.JSON.Output.Valid() || len(resp.Output) == 0 || resp.Error.Code != "" {
				kinds := make([]string, 0, len(resp.Output))
				for _, item := range resp.Output {
					kinds = append(kinds, string(item.Type)+"/"+string(item.Status))
				}
				log.Printf("[甲第助手] 终态输出不合法 output_valid=%v output_len=%d err_code=%q items=%v",
					resp.JSON.Output.Valid(), len(resp.Output), resp.Error.Code, kinds)
				return fail("protocol_error")
			}
			if result.Usage.State == "invalid" {
				return fail("usage_invalid")
			}
			if err := responsesCompleted(result, resp, schemas); err != nil {
				return fail(err.Code)
			}
			// A completed response is authoritative; do not wait for an unbounded
			// provider keep-alive or interpret EOF as another completion signal.
			if ctx.Err() != nil {
				return fail(responsesContextCode(ctx.Err()))
			}
			return result, nil
		case "error":
			return fail("provider_error")
		}
	}
	if ctx.Err() != nil {
		return fail(responsesContextCode(ctx.Err()))
	}
	if err := stream.Err(); err != nil {
		var ownErr *ResponsesError
		if errors.As(err, &ownErr) {
			return fail(ownErr.Code)
		}
		if errors.Is(err, errResponsesLimit) {
			return fail("output_too_large")
		}
		var apiErr *openai.Error
		if errors.As(err, &apiErr) {
			state.httpStatus = apiErr.StatusCode
			if apiErr.StatusCode == http.StatusTooManyRequests {
				return fail("rate_limited")
			}
			return fail("provider_error")
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return fail("timeout")
		}
		if errors.Is(err, context.Canceled) {
			return fail("cancelled")
		}
		return fail("protocol_error")
	}
	// Both EOF and [DONE] may end an SDK stream without an error.
	return fail("protocol_error")
}

func responsesContextCode(err error) string {
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	return "timeout"
}

func responsesSafeID(id string) bool {
	if len(id) == 0 || len(id) > 256 {
		return false
	}
	for _, c := range id {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func responsesSafeResponseID(id string) bool {
	return len(id) <= 128 && responsesSafeID(id)
}
