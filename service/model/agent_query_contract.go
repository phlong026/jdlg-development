package model

import (
	"errors"
	"time"
)

// A valid event cursor that cannot be continued must be replaced by a fresh
// owned Run snapshot. Malformed input still uses ErrAgentRunInvalid.
var ErrAgentQueryResetRequired = errors.New("agent event cursor requires a fresh snapshot")

// AgentResultReadWindow bounds signed previews per historical run, not the
// number of images a draw can request or the size of a child manifest.
const AgentResultReadWindow = 9

// Query records are internal service inputs. They have no JSON contract: the
// service constructs an explicit public projection and signs preview objects.
// No query record contains execution ciphertext or provider configuration.
type AgentQueryRun struct {
	IsCurrent                                bool
	ID, UserID, ConversationID               int64
	TaskNo, ConversationNo, Title, ModelCode string
	Status, CurrentStage, ErrorCode          string
	DesignBriefJSON                          string `json:"-"`
	CancelRequested, ArtifactsTruncated      bool
	InputTokens, OutputTokens                uint64
	UsageUnknown                             bool
	CreatedAt, UpdatedAt                     time.Time
	StartedAt, CompletedAt                   *time.Time
}

type AgentQueryMessage struct {
	TaskNo, Role, MessageType, ContentText string
	SequenceNo                             uint64
	CreatedAt                              time.Time
}

type AgentQueryStep struct {
	StepCode, StepName, Status, ToolName, ChildTaskNo, ErrorCode string
	ToolResultSummary                                            string
	StepOrder                                                    uint32
	Progress                                                     uint8
	StartedAt, CompletedAt                                       *time.Time
}

type AgentQueryArtifact struct {
	// Internal only. Never expose the review command or a parent's key.
	SpatialCommand      string `json:"-"`
	SpatialContinuation bool   `json:"-"`
	Record              AgentArtifactRecord
	TaskNo              string
	DownloadImageIndex  int // position among the child's complete images, not its original slot
}

type AgentRunSnapshotRecord struct {
	NextBatchTaskNo string
	Run             AgentQueryRun
	Request         AgentRunRequestMeta
	Messages        []AgentQueryMessage
	Attachments     []AgentAttachmentRecord
	Steps           []AgentQueryStep
	Artifacts       []AgentQueryArtifact
	SourceArtifact  *AgentQueryArtifact
	// Only a bounded, owned design receipt and its independently verified
	// earlier images. The private JSON is never a public response.
	DesignGoal      []byte               `json:"-"`
	DesignArtifacts []AgentQueryArtifact `json:"-"`
	DesignSources   map[string]bool      `json:"-"`
	LastEventID     uint64
}

type AgentConversationListItem struct {
	LastRunID                     int64
	LastError                     string
	DesignGoal                    []byte `json:"-"`
	HasDocument                   bool
	ID, UserID                    int64
	ConversationNo, Title, Status string
	LastRunTaskNo, LastRunStatus  string
	ImageConfirmationPending      bool
	LastMessageAt                 *time.Time
	CreatedAt                     time.Time
	CoverArtifact                 *AgentQueryArtifact
}

type AgentConversationPage struct {
	Items      []AgentConversationListItem
	NextCursor string
	HasMore    bool
}

type AgentConversationDetailRecord struct {
	Conversation AgentConversationListItem
	Runs         []AgentQueryRun
	Messages     []AgentQueryMessage
	Artifacts    []AgentQueryArtifact
	NextCursor   string
	HasMore      bool
}

type AgentQueryEvent struct {
	Seq               uint64
	Type, PayloadJSON string
	CreatedAt         time.Time
}

type AgentRunEventPage struct {
	Run          AgentQueryRun
	Events       []AgentQueryEvent
	LastEventID  uint64 // event head in the same repeatable-read snapshot
	NextAfterSeq uint64 // last returned event, or the input cursor for an empty page
	HasMore      bool   // persisted events remain; not a signal that the Run is active
}
