package model

import "time"

// AgentConversation 是甲地AI助手的长期会话。Conversation 是历史记录的聚合边界。
type AgentConversation struct {
	ID             int64      `json:"id" db:"id"`
	ConversationNo string     `json:"conversation_no" db:"conversation_no"`
	UserID         int64      `json:"user_id" db:"user_id"`
	Title          string     `json:"title" db:"title"`
	SummaryJSON    string     `json:"summary_json,omitempty" db:"summary_json"`
	LastRunID      *int64     `json:"last_run_id,omitempty" db:"last_run_id"`
	Status         string     `json:"status" db:"status"`
	LastMessageAt  *time.Time `json:"last_message_at,omitempty" db:"last_message_at"`
	CreatedAt      time.Time  `json:"created_at" db:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at" db:"updated_at"`
}

// AgentRun 表示一次用户提交或继续修改产生的独立执行。
type AgentRun struct {
	ID                    int64      `json:"id" db:"id"`
	TaskNo                string     `json:"task_no" db:"task_no"`
	ConversationID        int64      `json:"conversation_id" db:"conversation_id"`
	UserID                int64      `json:"user_id" db:"user_id"`
	ParentRunID           *int64     `json:"parent_run_id,omitempty" db:"parent_run_id"`
	ModelCode             string     `json:"model_code" db:"model_code"`
	ProviderCode          string     `json:"provider_code" db:"provider_code"`
	ModelID               string     `json:"model_id" db:"model_id"`
	Status                string     `json:"status" db:"status"`
	CurrentStage          string     `json:"current_stage" db:"current_stage"`
	UserPrompt            string     `json:"user_prompt" db:"user_prompt"`
	DesignBriefJSON       string     `json:"design_brief_json,omitempty" db:"design_brief_json"`
	ContextCiphertext     string     `json:"-" db:"context_ciphertext"`
	IdempotencyKey        string     `json:"-" db:"idempotency_key"`
	AttemptCount          uint32     `json:"attempt_count" db:"attempt_count"`
	LeaseOwner            string     `json:"-" db:"lease_owner"`
	LeaseUntil            *time.Time `json:"lease_until,omitempty" db:"lease_until"`
	HeartbeatAt           *time.Time `json:"heartbeat_at,omitempty" db:"heartbeat_at"`
	NextRetryAt           *time.Time `json:"next_retry_at,omitempty" db:"next_retry_at"`
	CancelRequested       bool       `json:"cancel_requested" db:"cancel_requested"`
	InputTokens           uint64     `json:"input_tokens" db:"input_tokens"`
	OutputTokens          uint64     `json:"output_tokens" db:"output_tokens"`
	EstimatedCostMicroUSD uint64     `json:"estimated_cost_microusd" db:"estimated_cost_microusd"`
	ErrorCode             string     `json:"error_code,omitempty" db:"error_code"`
	ErrorMessage          string     `json:"error_message,omitempty" db:"error_message"`
	StartedAt             *time.Time `json:"started_at,omitempty" db:"started_at"`
	CompletedAt           *time.Time `json:"completed_at,omitempty" db:"completed_at"`
	CreatedAt             time.Time  `json:"created_at" db:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at" db:"updated_at"`
}

// AgentMessage 保存用户和助手可见消息，不保存模型内部推理文本。
type AgentMessage struct {
	ID             int64     `json:"id" db:"id"`
	ConversationID int64     `json:"conversation_id" db:"conversation_id"`
	RunID          int64     `json:"run_id" db:"run_id"`
	UserID         int64     `json:"user_id" db:"user_id"`
	Role           string    `json:"role" db:"role"`
	MessageType    string    `json:"message_type" db:"message_type"`
	ContentText    string    `json:"content_text,omitempty" db:"content_text"`
	ContentJSON    string    `json:"content_json,omitempty" db:"content_json"`
	SequenceNo     uint64    `json:"sequence_no" db:"sequence_no"`
	CreatedAt      time.Time `json:"created_at" db:"created_at"`
}

// AgentRunStep 保存一个可展示的业务步骤或一次工具调用。
type AgentRunStep struct {
	ID                int64      `json:"id" db:"id"`
	RunID             int64      `json:"run_id" db:"run_id"`
	StepCode          string     `json:"step_code" db:"step_code"`
	StepName          string     `json:"step_name" db:"step_name"`
	StepOrder         uint32     `json:"step_order" db:"step_order"`
	Status            string     `json:"status" db:"status"`
	Progress          uint8      `json:"progress" db:"progress"`
	ToolName          string     `json:"tool_name,omitempty" db:"tool_name"`
	ToolCallID        *string    `json:"tool_call_id,omitempty" db:"tool_call_id"`
	ToolArgumentsJSON string     `json:"tool_arguments_json,omitempty" db:"tool_arguments_json"`
	ToolResultSummary string     `json:"tool_result_summary,omitempty" db:"tool_result_summary"`
	ChildTaskNo       string     `json:"child_task_no,omitempty" db:"child_task_no"`
	ErrorCode         string     `json:"error_code,omitempty" db:"error_code"`
	ErrorMessage      string     `json:"error_message,omitempty" db:"error_message"`
	StartedAt         *time.Time `json:"started_at,omitempty" db:"started_at"`
	CompletedAt       *time.Time `json:"completed_at,omitempty" db:"completed_at"`
	CreatedAt         time.Time  `json:"created_at" db:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at" db:"updated_at"`
}

// AgentAttachment 关联用户原始文件与 Conversation/Run；文件元数据本身复用 oss_files。
type AgentAttachment struct {
	ID                  int64      `json:"id" db:"id"`
	AttachmentNo        string     `json:"attachment_no" db:"attachment_no"`
	UserID              int64      `json:"user_id" db:"user_id"`
	ConversationID      *int64     `json:"conversation_id,omitempty" db:"conversation_id"`
	RunID               *int64     `json:"run_id,omitempty" db:"run_id"`
	OSSFileID           int64      `json:"oss_file_id" db:"oss_file_id"`
	FileName            string     `json:"file_name" db:"file_name"`
	MIMEType            string     `json:"mime_type" db:"mime_type"`
	FileSize            uint64     `json:"file_size" db:"file_size"`
	SHA256              string     `json:"sha256" db:"sha256"`
	FileKind            string     `json:"file_kind" db:"file_kind"`
	ParseStatus         string     `json:"parse_status" db:"parse_status"`
	OpenAIFileID        string     `json:"-" db:"openai_file_id"`
	OpenAIFileDeletedAt *time.Time `json:"-" db:"openai_file_deleted_at"`
	CreatedAt           time.Time  `json:"created_at" db:"created_at"`
	DeletedAt           *time.Time `json:"deleted_at,omitempty" db:"deleted_at"`
}

// AgentArtifact 是 Agent 生成的图片、文档等成果，parent_artifact_id 表示修改来源。
type AgentArtifact struct {
	ID               int64     `json:"id" db:"id"`
	ArtifactNo       string    `json:"artifact_no" db:"artifact_no"`
	ConversationID   int64     `json:"conversation_id" db:"conversation_id"`
	RunID            int64     `json:"run_id" db:"run_id"`
	UserID           int64     `json:"user_id" db:"user_id"`
	ParentArtifactID *int64    `json:"parent_artifact_id,omitempty" db:"parent_artifact_id"`
	ArtifactType     string    `json:"artifact_type" db:"artifact_type"`
	VersionNo        uint32    `json:"version_no" db:"version_no"`
	OSSFileID        *int64    `json:"oss_file_id,omitempty" db:"oss_file_id"`
	ObjectKey        string    `json:"object_key,omitempty" db:"object_key"`
	ChildAITaskNo    string    `json:"child_ai_task_no,omitempty" db:"child_ai_task_no"`
	Title            string    `json:"title" db:"title"`
	Description      string    `json:"description,omitempty" db:"description"`
	MetadataJSON     string    `json:"metadata_json,omitempty" db:"metadata_json"`
	Status           string    `json:"status" db:"status"`
	CreatedAt        time.Time `json:"created_at" db:"created_at"`
}

// AgentRunEvent 是可通过 SSE 续传的持久化事件。
type AgentRunEvent struct {
	ID          int64     `json:"id" db:"id"`
	RunID       int64     `json:"run_id" db:"run_id"`
	EventSeq    uint64    `json:"event_seq" db:"event_seq"`
	EventType   string    `json:"event_type" db:"event_type"`
	PayloadJSON string    `json:"payload_json" db:"payload_json"`
	CreatedAt   time.Time `json:"created_at" db:"created_at"`
}

// AgentModelCatalog 是前端可见模型代码到供应商实际模型的服务端映射。
type AgentModelCatalog struct {
	ReasoningEffortsJSON       string    `json:"reasoning_efforts_json,omitempty"`
	ReasoningEffort            string    `json:"reasoning_effort,omitempty"`
	ID                         int64     `json:"id" db:"id"`
	ModelCode                  string    `json:"model_code" db:"model_code"`
	DisplayName                string    `json:"display_name" db:"display_name"`
	ProviderCode               string    `json:"provider_code" db:"provider_code"`
	APIConfigID                *int64    `json:"api_config_id,omitempty" db:"api_config_id"`
	ModelID                    string    `json:"model_id" db:"model_id"`
	CapabilityJSON             string    `json:"capability_json,omitempty" db:"capability_json"`
	IsEnabled                  bool      `json:"is_enabled" db:"is_enabled"`
	IsDefault                  bool      `json:"is_default" db:"is_default"`
	SortOrder                  int       `json:"sort_order" db:"sort_order"`
	InputPricePerMillion       uint64    `json:"input_price_per_million" db:"input_price_per_million"`
	CachedInputPricePerMillion uint64    `json:"cached_input_price_per_million" db:"cached_input_price_per_million"`
	OutputPricePerMillion      uint64    `json:"output_price_per_million" db:"output_price_per_million"`
	Currency                   string    `json:"currency" db:"currency"`
	CreatedAt                  time.Time `json:"created_at" db:"created_at"`
	UpdatedAt                  time.Time `json:"updated_at" db:"updated_at"`
}

// AgentModelUsage 记录每次 Responses API 调用的 Token 与估算成本。
type AgentModelUsage struct {
	ID                int64  `json:"id" db:"id"`
	RunID             int64  `json:"run_id" db:"run_id"`
	UserID            int64  `json:"user_id" db:"user_id"`
	RequestSeq        uint32 `json:"request_seq" db:"request_seq"`
	ProviderCode      string `json:"provider_code" db:"provider_code"`
	ModelID           string `json:"model_id" db:"model_id"`
	ResponseID        string `json:"response_id" db:"response_id"`
	InputTokens       uint64 `json:"input_tokens" db:"input_tokens"`
	OutputTokens      uint64 `json:"output_tokens" db:"output_tokens"`
	CachedInputTokens uint64 `json:"cached_input_tokens" db:"cached_input_tokens"`
	// Prices are immutable micro-USD per million tokens snapshots for this request.
	InputPricePerMillion       uint64    `json:"input_price_per_million" db:"input_price_per_million"`
	CachedInputPricePerMillion uint64    `json:"cached_input_price_per_million" db:"cached_input_price_per_million"`
	OutputPricePerMillion      uint64    `json:"output_price_per_million" db:"output_price_per_million"`
	EstimatedCostMicroUSD      uint64    `json:"estimated_cost_microusd" db:"estimated_cost_microusd"`
	Currency                   string    `json:"currency" db:"currency"`
	RequestStatus              string    `json:"request_status" db:"request_status"`
	ErrorCode                  string    `json:"error_code,omitempty" db:"error_code"`
	CreatedAt                  time.Time `json:"created_at" db:"created_at"`
}

const (
	AgentRunStatusQueued           = "queued"
	AgentRunStatusValidating       = "validating"
	AgentRunStatusPreparingFiles   = "preparing_files"
	AgentRunStatusUnderstanding    = "understanding"
	AgentRunStatusWaitingTool      = "waiting_tool"
	AgentRunStatusExecutingTool    = "executing_tool"
	AgentRunStatusWaitingChildTask = "waiting_child_task"
	AgentRunStatusFinalizing       = "finalizing"
	AgentRunStatusRetryWaiting     = "retry_waiting"
	AgentRunStatusCompleted        = "completed"
	AgentRunStatusFailed           = "failed"
	AgentRunStatusCancelRequested  = "cancel_requested"
	AgentRunStatusCancelled        = "cancelled"
)
