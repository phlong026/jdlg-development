package agent

import (
	"context"
	"encoding/json"
	"time"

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
	RoomReply    json.RawMessage `json:"room_reply,omitempty"`
	RoomInput    string          `json:"room_input,omitempty"`
	RoomPhase    string          `json:"room_phase,omitempty"`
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
	RoomChecks                bool                     `json:"room_checks,omitempty"`
	PreviousRunID             int64                    `json:"previous_run_id,omitempty"`
	DesignPolicy              bool                     `json:"design_policy,omitempty"`
	Spatial                   bool                     `json:"spatial,omitempty"`
	FullBatch                 bool                     `json:"full_batch,omitempty"`
	DesignVersion             int64                    `json:"design_version,omitempty"`
	DesignDraft               bool                     `json:"design_draft,omitempty"`
	DraftDocumentNo           string                   `json:"draft_document_no,omitempty"`
	RevisionTarget            string                   `json:"revision_target,omitempty"`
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
	// ToolFailures counts consecutive failed tool calls; ToolsClosed marks a run
	// that may no longer execute tools and must answer in text.
	ToolFailures uint32 `json:"tool_failures,omitempty"`
	ToolsClosed  bool   `json:"tools_closed,omitempty"`
	// ToolRetryCount persists infrastructure recovery backoff for the current
	// tool call. It never changes the call's idempotent execution identity.
	ToolRetryCount uint32                 `json:"tool_retry_count,omitempty"`
	Pending        *RunResponseCheckpoint `json:"pending,omitempty"`
	VisibleText    string                 `json:"visible_text"`
	// ToolModelCall journals a model request made from inside a tool.
	ToolModelCall *RunToolModelCall `json:"tool_model_call,omitempty"`
}

// RunToolModelCall is written before a tool's model request is sent, holding
// the unknown-usage fact, and again with the real fact once it returns. A
// crash can therefore only backfill one of those two, never a third.
type RunToolModelCall struct {
	RoomRetryable bool                  `json:"room_retryable,omitempty"`
	Purpose       string                `json:"purpose"`
	Fact          model.AgentModelUsage `json:"fact"`
	Done          bool                  `json:"done"`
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
	SpatialParent    string // A validated parent document for reflow after review.
	Claim            model.AgentRunClaim
	ExecutionID      string
	Call             ToolCall
	ChildTaskNo      string
	AttachmentIDs    []string
	SourceArtifactID string
	// RequiredStyleRefs contains the images explicitly chosen for this design goal.
	RequiredStyleRefs []string
	FrozenTarget      *model.AgentIntentRecord
	FrozenExecution   bool
	DesignTarget      *DesignTarget
	DraftGoalVersion  int64 // Nonzero only for an explicitly requested draft of this goal.
	// SkipInternalReferenceLookup is used only for checkpoint syntax/replay
	// validation. The first real tool execution always performs ownership and
	// content validation through Assets before charging.
	SkipInternalReferenceLookup bool
	CancelRequested             bool
	// Model meters the tool's own model requests against the run.
	Model ModelCaller
	// Tasks lets the tool extend the conversation's task progress, as its run.
	Tasks     TaskStore
	TaskClaim model.AgentTaskUpdate
	// Assets stores files the tool produces for its own conversation.
	Assets InternalAssetStore
}

// ModelCaller lets a tool make metered model requests on behalf of its run.
type ModelCaller interface {
	// JSON performs one request whose answer must be JSON shaped by the strict
	// schema. Nothing is sent once the run's request budget is spent.
	JSON(ctx context.Context, call ModelJSONCall) (json.RawMessage, error)
}

type ModelJSONCall struct {
	Purpose         string // 记账用的用途名，如 analyze_plan
	SchemaName      string
	Schema          json.RawMessage
	Instructions    string
	UserContent     []json.RawMessage // Text and images within one user message.
	MaxOutputTokens int64
}

// Tool is one capability the model can call. A05 must check the fresh
// lease/cancel flag again in its own child-task and billing transaction; an
// in-memory preflight check alone is insufficient.
type Tool interface {
	Definitions() []ToolDefinition
	Advance(context.Context, ToolInvocation) (ToolOutcome, error)
}

// StepNamer resolves a tool step code such as "generate_image_2" to the name
// shown in progress, or "" for any other code.
type StepNamer interface{ StepName(code string) string }

// ToolRuntime is what the run services use for tools; production wires one
// ToolRegistry. Definitions lists the tools offered to new runs. Serves
// reports whether every tool frozen into an in-flight run can still execute
// with an unchanged definition.
type ToolRuntime interface {
	Tool
	StepNamer
	Serves(frozen []RunToolDefinition) bool
	// Timeout bounds one Advance of the named tool; 0 selects the default.
	Timeout(name string) time.Duration
}

// ToolOutcome is one Advance result. A completed outcome must carry a JSON
// output for the model; a child-task tool must also bring back its task number.
type ToolOutcome struct {
	Status       string // pending/completed/failed/cancelled
	ChildTaskNo  string
	Output       json.RawMessage
	ErrorCode    string
	ErrorMessage string // fixed, safe business message, not an upstream error
	// Images are stored files to show the model right after Output. Only their
	// references enter the encrypted context; bytes are read back per request.
	Images []model.AgentInternalObject
}
