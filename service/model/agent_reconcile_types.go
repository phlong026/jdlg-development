package model

import (
	"errors"
	"time"
)

var (
	ErrAgentReconcileInvalid     = errors.New("invalid Agent reconciliation options")
	ErrAgentReconcileNotFound    = errors.New("Agent reconciliation run not found")
	ErrAgentReconcileUnavailable = errors.New("Agent reconciliation unavailable")
)

// AgentReconcileOptions selects one Run or one bounded page. ThroughRunID is a
// candidate-ID anchor, not a historical accounting timestamp. Every page uses
// one current read-only repeatable-read snapshot; later pages can observe later
// settlements of those same candidates. UserID is an optional operator filter.
type AgentReconcileOptions struct {
	TaskNo       string
	UserID       int64
	AfterRunID   int64
	ThroughRunID int64
	Limit        int
}

type AgentReconcilePage struct {
	ReadOnly       bool                `json:"read_only"`
	ObservedAt     time.Time           `json:"observed_at"`
	ThroughRunID   string              `json:"through_run_id"`
	NextAfterRunID string              `json:"next_after_run_id"`
	HasMore        bool                `json:"has_more"`
	Runs           []AgentReconcileRun `json:"runs"`
}

// All amounts, tokens and database IDs use decimal strings. A JSON consumer
// must never round an unsigned 64-bit cost through a floating-point number.
// This report intentionally has no prompt, ciphertext, endpoint, provider
// credentials, file metadata, object key, signed URL or raw response field.
type AgentReconcileRun struct {
	RunID           string               `json:"run_id"`
	TaskNo          string               `json:"task_no"`
	UserID          string               `json:"user_id"`
	Status          string               `json:"status"`
	CancelRequested bool                 `json:"cancel_requested"`
	Usage           AgentReconcileUsage  `json:"usage"`
	Draws           []AgentReconcileDraw `json:"draws"`
	Issues          []string             `json:"issues"`
}

type AgentReconcileUsage struct {
	Currency                    string                       `json:"currency"`
	State                       string                       `json:"state"` // recorded / usage_unknown / in_flight / no_recorded_usage / invalid
	InFlight                    bool                         `json:"in_flight"`
	UnknownRequests             int                          `json:"unknown_requests"`
	InputTokens                 string                       `json:"input_tokens"`
	CachedInputTokens           string                       `json:"cached_input_tokens"`
	OutputTokens                string                       `json:"output_tokens"`
	RecordedCostMicroUSD        string                       `json:"recorded_cost_microusd"`
	RecomputedKnownCostMicroUSD string                       `json:"recomputed_known_cost_microusd"`
	RunInputTokens              string                       `json:"run_input_tokens"`
	RunOutputTokens             string                       `json:"run_output_tokens"`
	RunCostMicroUSD             string                       `json:"run_cost_microusd"`
	Requests                    []AgentReconcileUsageRequest `json:"requests"`
}

type AgentReconcileUsageRequest struct {
	RequestSeq                  uint32   `json:"request_seq"`
	Status                      string   `json:"status"`
	InputTokens                 string   `json:"input_tokens"`
	CachedInputTokens           string   `json:"cached_input_tokens"`
	OutputTokens                string   `json:"output_tokens"`
	InputPricePerMillion        string   `json:"input_price_microusd_per_million"`
	CachedInputPricePerMillion  string   `json:"cached_input_price_microusd_per_million"`
	OutputPricePerMillion       string   `json:"output_price_microusd_per_million"`
	RecordedCostMicroUSD        string   `json:"recorded_cost_microusd"`
	RecomputedKnownCostMicroUSD *string  `json:"recomputed_known_cost_microusd"`
	Issues                      []string `json:"issues"`
}

type AgentReconcileDraw struct {
	TaskNo              string   `json:"task_no"`
	Status              string   `json:"status"`
	DispatchState       string   `json:"dispatch_state"`
	SettlementState     string   `json:"settlement_state"`
	NeedsReconciliation bool     `json:"needs_reconciliation"`
	RequestedCount      int64    `json:"requested_count"`
	GeneratedCount      int64    `json:"generated_count"`
	ChargedStones       string   `json:"charged_stones"`
	RefundedStones      string   `json:"refunded_stones"`
	NetStones           string   `json:"net_stones"`
	ConsumeRecordCount  int64    `json:"consume_record_count"`
	ConsumeRecordStones string   `json:"consume_record_stones"`
	RefundRecordCount   int64    `json:"refund_record_count"`
	RefundRecordStones  string   `json:"refund_record_stones"`
	OrderCount          int64    `json:"order_count"`
	OriginalOrderStones string   `json:"original_order_stones"`
	StoredAPICostFen    *string  `json:"stored_api_cost_fen"`
	APICostCurrency     string   `json:"api_cost_currency"`
	APICostBasis        string   `json:"api_cost_basis"`
	Issues              []string `json:"issues"`
}
