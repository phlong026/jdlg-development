package agent

import (
	"context"
	"encoding/json"

	"service/model"
)

const RunContextMaxBytes = 8 << 20

const (
	RunPhaseReady         = "ready"
	RunPhaseModelReady    = "model_ready"
	RunPhaseModelInflight = "model_inflight"
	RunPhaseUsagePending  = "usage_pending"
	RunPhaseToolPending   = "tool_pending"
	RunPhaseFinalizing    = "finalizing"
)

type RunAttachmentRef struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	MIMEType string `json:"mime_type"`
	Kind     string `json:"kind"`
	Size     uint64 `json:"size"`
	SHA256   string `json:"sha256"`
}

type RunHistoryMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// The SDK-facing ToolDefinition/ToolCall deliberately do not serialize. These
// explicit copies are stored only inside the encrypted execution checkpoint.
type RunToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type RunToolCall struct {
	CallID       string          `json:"call_id"`
	Name         string          `json:"name"`
	OutputItemID string          `json:"output_item_id"`
	Arguments    json.RawMessage `json:"arguments"`
	ChildTaskNo  string          `json:"child_task_no,omitempty"`
	Started      bool            `json:"started,omitempty"`
}

type RunResponseCheckpoint struct {
	ResponseID  string                `json:"response_id"`
	Text        string                `json:"text"`
	OutputItems []json.RawMessage     `json:"output_items"`
	ToolCalls   []RunToolCall         `json:"tool_calls"`
	Usage       ResponsesUsage        `json:"usage"`
	Status      string                `json:"status"`
	Refused     bool                  `json:"refused"`
	Error       *ResponsesError       `json:"error,omitempty"`
	UsageRecord model.AgentModelUsage `json:"usage_record"`
}

// Replay holds only model output and tool output items. File input data URLs are
// rebuilt from immutable owned references and are never persisted in this blob.
type RunExecutionContext struct {
	Version                   int                      `json:"version"`
	RequestPurpose            string                   `json:"request_purpose,omitempty"`
	Intent                    *model.AgentIntentRecord `json:"intent,omitempty"`
	Phase                     string                   `json:"phase"`
	Selection                 ModelSelection           `json:"selection"`
	Prompt                    string                   `json:"prompt"`
	Attachments               []RunAttachmentRef       `json:"attachments"`
	SourceArtifactID          string                   `json:"source_artifact_id,omitempty"`
	SourceArtifactDescription string                   `json:"source_artifact_description,omitempty"`
	History                   []RunHistoryMessage      `json:"history"`
	SummaryJSON               string                   `json:"summary_json,omitempty"`
	Tools                     []RunToolDefinition      `json:"tools"`
	Replay                    []json.RawMessage        `json:"replay"`
	RequestSeq                uint32                   `json:"request_seq"`
	SafeRetryCount            uint32                   `json:"safe_retry_count"`
	ToolCount                 uint32                   `json:"tool_count"`
	ToolIndex                 int                      `json:"tool_index"`
	Pending                   *RunResponseCheckpoint   `json:"pending,omitempty"`
	VisibleText               string                   `json:"visible_text"`
}

type RunModelCatalog interface {
	Resolve(context.Context, string, []string) (ModelSelection, error)
	Connection(context.Context, ModelSelection) (ResponsesConnection, error)
}

type RunFileReader interface {
	Read(context.Context, int64, string) (AttachmentInput, error)
}

type RunUsageRecorder interface {
	Record(context.Context, *model.AgentModelUsage) error
}

type RunResponder interface {
	Respond(context.Context, ResponsesRequest, func(string) error) (*ResponsesResult, error)
}

type RunResponderFactory func(ResponsesConnection) (RunResponder, error)

type ToolInvocation struct {
	Claim            model.AgentRunClaim
	ExecutionID      string
	Call             ToolCall
	ChildTaskNo      string
	AttachmentIDs    []string
	SourceArtifactID string
	FrozenTarget     *model.AgentIntentRecord
	FrozenExecution  bool
	CancelRequested  bool
}

// A05 must check this fresh lease/cancel flag again in its own child-task and
// billing transaction. An in-memory preflight check alone is insufficient.
type ToolRuntime interface {
	Definitions() []ToolDefinition
	Advance(context.Context, ToolInvocation) (ToolOutcome, error)
}

type ToolOutcome struct {
	Status       string // pending/completed/failed/cancelled
	ChildTaskNo  string
	Output       json.RawMessage
	ErrorCode    string
	ErrorMessage string // fixed, safe business message, not an upstream error
}
