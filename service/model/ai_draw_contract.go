package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrAIDrawPriceChanged           = errors.New("drawing quote changed")
	ErrAIDrawInvalid                = errors.New("invalid drawing request")
	ErrAIDrawNotFound               = errors.New("drawing task not found")
	ErrAIDrawConflict               = errors.New("drawing request conflicts with stored state")
	ErrAIDrawQuota                  = errors.New("drawing request image quota exceeded")
	ErrAIDrawUnavailable            = errors.New("drawing service unavailable")
	ErrAIDrawCancelled              = errors.New("drawing request cancelled before dispatch")
	ErrAIDrawDispatchAlreadyStarted = errors.New("drawing dispatch already started")
)

// Guard comes only from the authenticated Agent runtime, never client payload.
// ExecutionID is A04's stable tool_<sha256(run, provider_call)> identity.
type AIDrawAgentGuard struct {
	ManagedColorPlan   bool
	RoomCrop           *AgentImageRegion
	PlanControl        *AgentPlanControl `json:"-"`
	RepairBox          *AgentImageRegion
	ExpectedUnitStones *int64
	RunID              int64
	ConversationID     int64
	LeaseOwner         string
	ExecutionID        string
	RequestDigest      string
	AttachmentIDs      []string
	SourceArtifactID   string
	// InternalReferences are files tools stored for the same conversation: a
	// split page, a room crop. They are read back from the internal store at
	// dispatch, never from a client URL.
	InternalReferences []AgentInternalObject
}

type AIDrawCreateInput struct {
	UserID   int64
	TaskNo   string // legacy: random 32 hex; Agent: empty or AgentDrawTaskNo(ExecutionID)
	Scene    string
	ToolID   int64
	Agent    *AIDrawAgentGuard
	Template *TemplateDrawIntent
	// BindTemplate applies the verified locked template to the private payload copy.
	BindTemplate func(*Template)
}

// Freeze is pure local work. The store supplies the locked current price and
// owns the charge calculation, server metadata and final generation count.
type AIDrawFrozen struct {
	PayloadJSON   string
	GenerateCount int64
	BillingTitle  string // trusted local freeze output, never read from payload
}

type AIDrawTask struct {
	AITask
	AgentRunID     *int64
	ConversationID int64
	ExecutionID    string
	DispatchState  string // empty for legacy; queued/request_sent/uncertain/resolved
	DispatchedAt   *time.Time
	RequestedCount int64
	GeneratedCount int64
	ChargedStones  int64
	RefundedStones int64
	Reused         bool
}

// Settle's result is prepared by the existing request pool and contains no raw
// credentials. uncertain preserves the charge and requires later reconciliation;
// it never means that an upstream job definitely failed.
type AIDrawSettlement struct {
	TaskNo string
	Status string // success/failed/uncertain, empty for a receipt
	// ReceiptOnly records provider job IDs while polling, without settlement.
	ReceiptOnly bool
	// A local failure prepared before dispatch is stale once another worker
	// wins the dispatch CAS. It can only settle a still-unsent task.
	PreDispatchFailure bool
	GeneratedCount     int64
	ResultPayload      json.RawMessage
	ErrorCode          string
	ErrorMessage       string
	UsedModel          string
	APIEndpoint        string
	ProviderCode       string
	APICost            int64
}

// Agent manifests are internal object references, not public URLs. Preview and
// thumbnail remain optional until required post-processing has finished.
type AgentImageManifest struct {
	Version int                `json:"version"`
	Images  []AgentStoredImage `json:"images"`
}

type AgentStoredImage struct {
	Index     int                `json:"index"`
	Raw       AgentStoredObject  `json:"raw"`
	Preview   *AgentStoredObject `json:"preview,omitempty"`
	Thumbnail *AgentStoredObject `json:"thumbnail,omitempty"`
}

type AgentStoredObject struct {
	ObjectKey string `json:"object_key"`
	Size      int64  `json:"size"`
	MIMEType  string `json:"mime_type"`
	SHA256    string `json:"sha256"`
}

// AgentDrawTaskNo is a stable 32-character child ID. The prefix permits legacy
// code to fail closed without querying optional Agent columns before migration;
// the store still verifies authoritative DB associations on every Agent lookup.
func AgentDrawTaskNo(executionID string) string {
	sum := sha256.Sum256([]byte(executionID))
	return "agt_" + hex.EncodeToString(sum[:])[:28]
}
