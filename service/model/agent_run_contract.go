package model

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrAgentRunNotFound  = errors.New("agent run not found")
	ErrAgentRunInvalid   = errors.New("invalid agent run")
	ErrAgentRunConflict  = errors.New("agent run request conflicts with existing state")
	ErrAgentRunQuota     = errors.New("agent run quota exceeded")
	ErrAgentRunLeaseLost = errors.New("agent run lease lost")
)

// Stored in the original user message, independently of disposable ciphertext.
// Attachment order is semantic; row locking may sort a separate copy.
type AgentRunRequestMeta struct {
	SourceRefs              json.RawMessage  `json:"source_refs,omitempty"`
	DirectImageRelease      string           `json:"direct_image_release,omitempty"`
	ImageApproval           *AgentImageQuote `json:"image_approval,omitempty"`
	RequestDigest           string           `json:"request_digest"`
	RequestedConversationNo string           `json:"requested_conversation_no"`
	AttachmentIDs           []string         `json:"attachment_ids"`
	SourceArtifactID        string           `json:"source_artifact_id,omitempty"`
}

// AgentProjectContextBinding is assembled from the server's live project
// resolver. It is never decoded from an Agent HTTP request or model output.
// Creation persists it with the new conversation before the run is committed.
type AgentProjectContextBinding struct {
	ProjectID string
	Project   json.RawMessage
	Notes     json.RawMessage
	Source    string
}

type AgentRunRecord struct {
	Run            AgentRun
	ConversationNo string
	Request        AgentRunRequestMeta
}

type AgentRunCreateSpec struct {
	// PrepareDesignBatch validates and freezes the chosen work under the
	// conversation and task locks. It must not make external calls.
	PrepareDesignBatch func(previous, run int64, raw []byte) ([]byte, *AgentIntentRecord, error)
	Run                AgentRun
	NewConversationNo  string
	Title              string
	Request            AgentRunRequestMeta
	ProjectContext     *AgentProjectContextBinding
	MaxActivePerUser   int
	MaxRunsPerUserDay  int
}

// Only metadata and bounded completed conversation messages, never file bodies.
// Seal is a pure local operation inside the creation transaction.
type AgentRunSeed struct {
	PreviousRunID  int64
	Record         AgentRunRecord
	Attachments    []AgentAttachment
	SourceArtifact *AgentArtifact
	History        []AgentMessage
	SummaryJSON    string
}

type AgentRunClaim struct{ AgentRunRecord }

type AgentEventInput struct {
	Type    string
	Payload json.RawMessage
}

// Only the worker can schedule a continuation. Neither the HTTP request nor
// model output provides a run spec or a sealing function.
type AgentNextBatch struct {
	Spec AgentRunCreateSpec
	Seal func(AgentRunSeed) (string, error)
}

// A spatial replacement swaps the task and its visible receipt together.
// TaskVersion fences any intervening edits after the worker read the task.
type AgentSpatialPublication struct {
	TaskVersion uint64
	Goal        json.RawMessage
}

// Typed checkpoint, accepted only from a fresh lease. State, visible text, steps
// and events commit atomically; terminal writes always release the lease.
type AgentRunCheckpoint struct {
	SpatialPublication *AgentSpatialPublication
	NextBatch          *AgentNextBatch
	Status             string
	Stage              string
	ContextCiphertext  string
	Intent             *AgentIntentRecord
	DesignReceipt      json.RawMessage // private, terminal snapshot of the server-verified deliverables
	ErrorCode          string
	ErrorMessage       string
	VisibleText        *string
	MessageDelta       string
	Step               *AgentRunStep
	Events             []AgentEventInput
	Release            bool
	RetryAfter         time.Duration
}

// A04's execution interface. A06 adds owned query APIs without changing these
// write and fencing contracts. Each method uses context-aware database calls.
type AgentRunRepository interface {
	ByIdempotency(context.Context, int64, string) (*AgentRunRecord, error)
	Find(context.Context, int64, string) (*AgentRunRecord, error)
	Create(context.Context, AgentRunCreateSpec, func(AgentRunSeed) (string, error)) (*AgentRunRecord, error)
	ImagePriceCeiling(context.Context, bool) (int64, error)
	ConfirmImages(context.Context, int64, string, AgentImageQuote) (*AgentRunRecord, error)
	Cancel(context.Context, int64, string) (*AgentRunRecord, error)
	Claim(context.Context, time.Duration) (*AgentRunClaim, error)
	// Renew returns the current cancel_requested flag, not lease freshness.
	// A stale, expired or terminal lease must return ErrAgentRunLeaseLost.
	Renew(context.Context, int64, string, time.Duration) (bool, error)
	Checkpoint(context.Context, int64, string, AgentRunCheckpoint) (*AgentRunRecord, error)
}

func AgentRunTerminal(status string) bool {
	return status == AgentRunStatusCompleted || status == AgentRunStatusFailed || status == AgentRunStatusCancelled
}
