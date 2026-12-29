package agent

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"service/model"
)

var ErrQueryUnavailable = errors.New("agent query service unavailable")

type QueryRepository interface {
	OwnedRunSnapshot(context.Context, int64, string) (*model.AgentRunSnapshotRecord, error)
	ListOwnedConversations(context.Context, int64, string, int) (*model.AgentConversationPage, error)
	OwnedConversationDetail(context.Context, int64, string, string, int) (*model.AgentConversationDetailRecord, error)
	OwnedRunEvents(context.Context, int64, string, uint64, int) (*model.AgentRunEventPage, error)
}

// Query signing does not require model credentials, a readable execution
// context, file bytes, or a currently enabled model catalog entry.
type QueryPreviewSigner interface {
	PreviewURL(context.Context, string) (string, error)
}

type QueryUsageView struct {
	InputTokens  uint64 `json:"input_tokens"`
	OutputTokens uint64 `json:"output_tokens"`
	Unknown      bool   `json:"unknown"`
}

type QueryRunView struct {
	ConversationID     string                   `json:"conversation_id"`
	TaskNo             string                   `json:"task_no"`
	Title              string                   `json:"title"`
	ModelCode          string                   `json:"model_code"`
	Status             string                   `json:"status"`
	CurrentStage       string                   `json:"current_stage"`
	CancelRequested    bool                     `json:"cancel_requested"`
	ArtifactsTruncated bool                     `json:"artifacts_truncated,omitempty"`
	ErrorCode          string                   `json:"error_code,omitempty"`
	ErrorMessage       string                   `json:"error_message,omitempty"`
	Retryable          bool                     `json:"retryable"`
	Intent             *model.AgentIntentRecord `json:"intent,omitempty"`
	Usage              QueryUsageView           `json:"usage"`
	CreatedAt          time.Time                `json:"created_at"`
	UpdatedAt          time.Time                `json:"updated_at"`
	StartedAt          *time.Time               `json:"started_at,omitempty"`
	CompletedAt        *time.Time               `json:"completed_at,omitempty"`
}

type QueryMessageView struct {
	TaskNo      string    `json:"task_no"`
	Role        string    `json:"role"`
	MessageType string    `json:"message_type"`
	ContentText string    `json:"content_text"`
	SequenceNo  string    `json:"sequence_no"`
	CreatedAt   time.Time `json:"created_at"`
}

type QueryAttachmentView struct {
	AttachmentView
	PreviewUnavailable bool `json:"preview_unavailable"`
}

type QueryStepView struct {
	StepCode  string `json:"step_code"`
	StepName  string `json:"step_name"`
	StepOrder uint32 `json:"step_order"`
	Status    string `json:"status"`
	Progress  uint8  `json:"progress"`
	ToolName  string `json:"tool_name,omitempty"`
	// ToolResultSummary is the bounded human-readable outcome of one tool call,
	// used by the detail page to explain what a step actually produced.
	ToolResultSummary string     `json:"tool_result_summary,omitempty"`
	ChildTaskNo       string     `json:"child_task_no,omitempty"`
	ErrorCode         string     `json:"error_code,omitempty"`
	ErrorMessage      string     `json:"error_message,omitempty"`
	StartedAt         *time.Time `json:"started_at,omitempty"`
	CompletedAt       *time.Time `json:"completed_at,omitempty"`
}

type QueryArtifactView struct {
	ArtifactID         string    `json:"artifact_id"`
	ParentArtifactID   string    `json:"parent_artifact_id,omitempty"`
	TaskNo             string    `json:"task_no"`
	ChildTaskNo        string    `json:"child_task_no"`
	ArtifactType       string    `json:"artifact_type"`
	VersionNo          uint32    `json:"version_no"`
	ImageIndex         int       `json:"image_index"`
	DownloadImageIndex int       `json:"download_image_index"`
	Title              string    `json:"title"`
	Description        string    `json:"description,omitempty"`
	Status             string    `json:"status"`
	PreviewURL         string    `json:"preview_url"`
	ThumbnailURL       string    `json:"thumbnail_url"`
	PreviewUnavailable bool      `json:"preview_unavailable"`
	CreatedAt          time.Time `json:"created_at"`
}

// QueryDocumentView is the public handle for an assembled proposal PDF. The
// PDF itself is fetched through the authorized download endpoint, never by
// exposing its private object key.
type QueryDocumentView struct {
	DocumentNo       string `json:"document_no"`
	ParentDocumentNo string `json:"parent_document_no,omitempty"`
	RunID            int64  `json:"run_id"`
	CurrentRun       bool   `json:"current_run,omitempty"`
	VersionNo        uint32 `json:"version_no"`
	Title            string `json:"title"`
	CoverURL         string `json:"cover_url"`
	DownloadURL      string `json:"download_url"`
	CoverUnavailable bool   `json:"cover_unavailable"`
}

type RunSnapshotView struct {
	QueryRunView
	SourceUnavailableCount int                   `json:"source_unavailable_count,omitempty"`
	Sources                []SourceView          `json:"sources,omitempty"`
	WebStatus              string                `json:"web_status,omitempty"`
	NextBatchTaskNo        string                `json:"next_batch_task_no,omitempty"`
	UserMessage            QueryMessageView      `json:"user_message"`
	AssistantMessage       QueryMessageView      `json:"assistant_message"`
	Attachments            []QueryAttachmentView `json:"attachments"`
	Steps                  []QueryStepView       `json:"steps"`
	Artifacts              []QueryArtifactView   `json:"artifacts"`
	Documents              []QueryDocumentView   `json:"documents,omitempty"`
	SourceArtifact         *QueryArtifactView    `json:"source_artifact,omitempty"`
	DesignProgress         *QueryDesignProgress  `json:"design_progress,omitempty"`
	LastEventID            string                `json:"last_event_id"`
}

type ConversationListView struct {
	TaskSummary
	HasDeliverable           bool               `json:"has_deliverable"`
	ConversationID           string             `json:"conversation_id"`
	Title                    string             `json:"title"`
	Status                   string             `json:"status"`
	LastRunTaskNo            string             `json:"last_run_task_no"`
	LastRunStatus            string             `json:"last_run_status"`
	LastMessageAt            *time.Time         `json:"last_message_at,omitempty"`
	CreatedAt                time.Time          `json:"created_at"`
	CoverArtifact            *QueryArtifactView `json:"cover_artifact,omitempty"`
	ImageConfirmationPending bool               `json:"image_confirmation_pending,omitempty"`
}

type ConversationPageView struct {
	Items      []ConversationListView `json:"items"`
	NextCursor string                 `json:"next_cursor"`
	HasMore    bool                   `json:"has_more"`
}

type ConversationDetailView struct {
	Conversation ConversationListView `json:"conversation"`
	Runs         []QueryRunView       `json:"runs"`
	Messages     []QueryMessageView   `json:"messages"`
	Artifacts    []QueryArtifactView  `json:"artifacts"`
	Documents    []QueryDocumentView  `json:"documents,omitempty"`
	NextCursor   string               `json:"next_cursor"`
	HasMore      bool                 `json:"has_more"`
}

// These two types belong to the server-to-SSE boundary, not a JSON response.
// The route emits Seq as a decimal SSE id and writes only the safe Payload.
type RunEventView struct {
	Seq     uint64
	Type    string
	Payload json.RawMessage
}

type RunEventPageView struct {
	ImageConfirmationPending bool
	Status                   string
	Events                   []RunEventView
	LastEventID              uint64
	NextAfterSeq             uint64
	HasMore                  bool
}
