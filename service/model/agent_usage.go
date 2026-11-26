package model

import (
	"context"
	"database/sql"
	"errors"
	"math/big"
	"unicode/utf8"
)

var (
	ErrAgentUsageInvalid  = errors.New("invalid agent usage record")
	ErrAgentUsageConflict = errors.New("agent usage request already recorded with different content")
	ErrAgentUsageOverflow = errors.New("agent usage total exceeds supported range")
)

type AgentUsageModel struct{ DB *sql.DB }

func NewAgentUsageModel(db *sql.DB) *AgentUsageModel { return &AgentUsageModel{DB: db} }

// EstimateAgentUsageCost returns micro-USD. Prices are micro-USD per million
// tokens. Cached input is part of InputTokens, so charge it once at its separate
// rate, sum the exact numerators, then round up once for this provider request.
// big.Int permits a valid uint64 result even when intermediate products do not
// fit uint64; no floating-point rounding or wrapped arithmetic is used.
func EstimateAgentUsageCost(u AgentModelUsage) (uint64, error) {
	if u.CachedInputTokens > u.InputTokens {
		return 0, ErrAgentUsageInvalid
	}
	total := new(big.Int)
	for _, part := range [][2]uint64{{u.InputTokens - u.CachedInputTokens, u.InputPricePerMillion}, {u.CachedInputTokens, u.CachedInputPricePerMillion}, {u.OutputTokens, u.OutputPricePerMillion}} {
		term := new(big.Int).Mul(new(big.Int).SetUint64(part[0]), new(big.Int).SetUint64(part[1]))
		total.Add(total, term)
	}
	total.Add(total, big.NewInt(999999))
	total.Quo(total, big.NewInt(1000000))
	if !total.IsUint64() {
		return 0, ErrAgentUsageOverflow
	}
	return total.Uint64(), nil
}

func validateAgentUsage(u *AgentModelUsage) error {
	if u == nil || u.RunID <= 0 || u.UserID <= 0 || u.RequestSeq == 0 || !agentProviderCode.MatchString(u.ProviderCode) ||
		!validAgentCatalogText(u.ModelID, 128) || !utf8.ValidString(u.ResponseID) || len(u.ResponseID) > 128 || len(u.ErrorCode) > 64 || u.Currency != "USD" {
		return ErrAgentUsageInvalid
	}
	switch u.RequestStatus {
	case "success", "failed", "cancelled":
	case "usage_unknown":
		if u.InputTokens != 0 || u.CachedInputTokens != 0 || u.OutputTokens != 0 || u.EstimatedCostMicroUSD != 0 {
			return ErrAgentUsageInvalid
		}
	default:
		return ErrAgentUsageInvalid
	}
	cost, err := EstimateAgentUsageCost(*u)
	if err != nil {
		return err
	}
	if cost != u.EstimatedCostMicroUSD {
		return ErrAgentUsageInvalid
	}
	return nil
}

const agentUsageColumns = `id,run_id,user_id,request_seq,provider_code,model_id,response_id,
	input_tokens,output_tokens,cached_input_tokens,input_price_per_million,cached_input_price_per_million,
	output_price_per_million,estimated_cost_microusd,currency,request_status,error_code,created_at`

func scanAgentUsage(row aiAPIConfigScanner) (*AgentModelUsage, error) {
	u := &AgentModelUsage{}
	err := row.Scan(&u.ID, &u.RunID, &u.UserID, &u.RequestSeq, &u.ProviderCode, &u.ModelID, &u.ResponseID,
		&u.InputTokens, &u.OutputTokens, &u.CachedInputTokens, &u.InputPricePerMillion, &u.CachedInputPricePerMillion,
		&u.OutputPricePerMillion, &u.EstimatedCostMicroUSD, &u.Currency, &u.RequestStatus, &u.ErrorCode, &u.CreatedAt)
	return u, err
}

func sameAgentUsage(a, b *AgentModelUsage) bool {
	left, right := a, b
	// Ignore persistence-assigned fields, while comparing every request fact,
	// including price snapshots, unknown/failure status and response identity.
	return left.RunID == right.RunID && left.UserID == right.UserID && left.RequestSeq == right.RequestSeq &&
		left.ProviderCode == right.ProviderCode && left.ModelID == right.ModelID && left.ResponseID == right.ResponseID &&
		left.InputTokens == right.InputTokens && left.OutputTokens == right.OutputTokens && left.CachedInputTokens == right.CachedInputTokens &&
		left.InputPricePerMillion == right.InputPricePerMillion && left.CachedInputPricePerMillion == right.CachedInputPricePerMillion &&
		left.OutputPricePerMillion == right.OutputPricePerMillion && left.EstimatedCostMicroUSD == right.EstimatedCostMicroUSD &&
		left.Currency == right.Currency && left.RequestStatus == right.RequestStatus && left.ErrorCode == right.ErrorCode
}

// Record atomically inserts immutable per-request usage and updates the parent
// Run totals. Retries of identical facts are no-ops; changed facts conflict.
// Missing/invalid upstream usage must explicitly use usage_unknown, never an
// apparently successful zero-cost record.
func (m *AgentUsageModel) Record(ctx context.Context, u *AgentModelUsage) error {
	if m == nil || m.DB == nil {
		return ErrAgentUsageInvalid
	}
	if err := validateAgentUsage(u); err != nil {
		return err
	}
	tx, err := m.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var owner int64
	var provider, modelID string
	var inputTotal, outputTotal, costTotal uint64
	if err := tx.QueryRowContext(ctx, `SELECT user_id,provider_code,model_id,input_tokens,output_tokens,estimated_cost_microusd
		FROM agent_runs WHERE id=? FOR UPDATE`, u.RunID).Scan(&owner, &provider, &modelID, &inputTotal, &outputTotal, &costTotal); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrAgentUsageInvalid
		}
		return err
	}
	if owner != u.UserID || provider != u.ProviderCode || modelID != u.ModelID {
		return ErrAgentUsageInvalid
	}
	existing, err := scanAgentUsage(tx.QueryRowContext(ctx, "SELECT "+agentUsageColumns+" FROM agent_model_usage WHERE run_id=? AND request_seq=? FOR UPDATE", u.RunID, u.RequestSeq))
	if err == nil {
		if !sameAgentUsage(existing, u) {
			return ErrAgentUsageConflict
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		u.ID, u.CreatedAt = existing.ID, existing.CreatedAt
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	max := ^uint64(0)
	if inputTotal > max-u.InputTokens || outputTotal > max-u.OutputTokens || costTotal > max-u.EstimatedCostMicroUSD {
		return ErrAgentUsageOverflow
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO agent_model_usage
		(run_id,user_id,request_seq,provider_code,model_id,response_id,input_tokens,output_tokens,cached_input_tokens,
		input_price_per_million,cached_input_price_per_million,output_price_per_million,estimated_cost_microusd,currency,request_status,error_code)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, u.RunID, u.UserID, u.RequestSeq, u.ProviderCode, u.ModelID, u.ResponseID, u.InputTokens, u.OutputTokens, u.CachedInputTokens,
		u.InputPricePerMillion, u.CachedInputPricePerMillion, u.OutputPricePerMillion, u.EstimatedCostMicroUSD, u.Currency, u.RequestStatus, u.ErrorCode)
	if err != nil {
		return err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE agent_runs SET input_tokens=?,output_tokens=?,estimated_cost_microusd=? WHERE id=? AND user_id=?`,
		inputTotal+u.InputTokens, outputTotal+u.OutputTokens, costTotal+u.EstimatedCostMicroUSD, u.RunID, u.UserID); err != nil {
		return err
	}
	saved, err := scanAgentUsage(tx.QueryRowContext(ctx, "SELECT "+agentUsageColumns+" FROM agent_model_usage WHERE id=?", id))
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	u.ID, u.CreatedAt = saved.ID, saved.CreatedAt
	return nil
}
