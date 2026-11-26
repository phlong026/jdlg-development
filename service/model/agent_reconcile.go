package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"time"
)

const (
	agentReconcileDefaultLimit = 50
	agentReconcileMaxLimit     = 100
	agentReconcileMaxUsage     = 64
	agentReconcileMaxDraws     = 16
)

type AgentReconcileModel struct{ DB *sql.DB }

func NewAgentReconcileModel(db *sql.DB) *AgentReconcileModel {
	return &AgentReconcileModel{DB: db}
}

func normalizeAgentReconcileOptions(in AgentReconcileOptions) (AgentReconcileOptions, error) {
	if in.UserID < 0 || in.AfterRunID < 0 || in.ThroughRunID < 0 || in.Limit < 0 || in.Limit > agentReconcileMaxLimit ||
		(in.ThroughRunID > 0 && in.AfterRunID > in.ThroughRunID) {
		return in, ErrAgentReconcileInvalid
	}
	if in.TaskNo != "" && (!agentRunNoPattern.MatchString(in.TaskNo) || in.AfterRunID != 0 || in.ThroughRunID != 0 || in.Limit != 0) {
		return in, ErrAgentReconcileInvalid
	}
	if in.Limit == 0 {
		in.Limit = agentReconcileDefaultLimit
	}
	return in, nil
}

// Inspect compares persisted facts without changing any fact or account. It
// does not retry requests, call providers/COS, replace usage_unknown, reprice
// historical drawing costs, initialize schema, or execute settlement. A page
// is consistent within its read-only RR transaction. Its ID anchor only fixes
// the candidate set; it does not freeze accounting facts across page requests.
func (m *AgentReconcileModel) Inspect(ctx context.Context, in AgentReconcileOptions) (*AgentReconcilePage, error) {
	options, err := normalizeAgentReconcileOptions(in)
	if err != nil || ctx == nil {
		return nil, ErrAgentReconcileInvalid
	}
	if m == nil || m.DB == nil {
		return nil, ErrAgentReconcileUnavailable
	}
	tx, err := m.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, agentReconcileReadError(ctx, err)
	}
	defer tx.Rollback()
	page, err := inspectAgentReconcileTx(ctx, tx, options)
	if err != nil {
		return nil, agentReconcileReadError(ctx, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, agentReconcileReadError(ctx, err)
	}
	return page, nil
}

func agentReconcileReadError(ctx context.Context, err error) error {
	if errors.Is(err, ErrAgentReconcileNotFound) || errors.Is(err, ErrAgentReconcileInvalid) {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Database/driver errors may contain connection information or persisted
	// values. They never cross this diagnostic boundary.
	return ErrAgentReconcileUnavailable
}

type agentReconcileRunRow struct {
	id, userID                      int64
	taskNo, status                  string
	cancelRequested                 bool
	inputTokens, outputTokens, cost uint64
}

func inspectAgentReconcileTx(ctx context.Context, tx *sql.Tx, options AgentReconcileOptions) (*AgentReconcilePage, error) {
	page := &AgentReconcilePage{ReadOnly: true, Runs: []AgentReconcileRun{}, NextAfterRunID: strconv.FormatInt(options.AfterRunID, 10)}
	var observedAt string
	if err := tx.QueryRowContext(ctx, "SELECT DATE_FORMAT(UTC_TIMESTAMP(3),'%Y-%m-%dT%H:%i:%s.%fZ')").Scan(&observedAt); err != nil {
		return nil, err
	}
	// Read an explicit UTC string rather than a DATETIME: the driver's loc
	// setting must not reinterpret this server UTC wall clock as local time.
	var err error
	page.ObservedAt, err = time.Parse(time.RFC3339Nano, observedAt)
	if err != nil {
		return nil, ErrAgentReconcileUnavailable
	}
	anchor := options.ThroughRunID
	if anchor == 0 {
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(id),0) FROM agent_runs").Scan(&anchor); err != nil {
			return nil, err
		}
	}
	page.ThroughRunID = strconv.FormatInt(anchor, 10)
	where := "id>? AND id<=?"
	args := []any{options.AfterRunID, anchor}
	if options.TaskNo != "" {
		where, args = "task_no=?", []any{options.TaskNo}
	}
	if options.UserID > 0 {
		where += " AND user_id=?"
		args = append(args, options.UserID)
	}
	args = append(args, options.Limit+1)
	rows, err := tx.QueryContext(ctx, `SELECT id,task_no,user_id,status,cancel_requested,input_tokens,output_tokens,estimated_cost_microusd
		FROM agent_runs WHERE `+where+" ORDER BY id LIMIT ?", args...)
	if err != nil {
		return nil, err
	}
	var runs []agentReconcileRunRow
	for rows.Next() {
		var run agentReconcileRunRow
		if err := rows.Scan(&run.id, &run.taskNo, &run.userID, &run.status, &run.cancelRequested, &run.inputTokens, &run.outputTokens, &run.cost); err != nil {
			rows.Close()
			return nil, err
		}
		runs = append(runs, run)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if options.TaskNo != "" && len(runs) == 0 {
		return nil, ErrAgentReconcileNotFound
	}
	page.HasMore = len(runs) > options.Limit
	if page.HasMore {
		runs = runs[:options.Limit]
	}
	for _, row := range runs {
		item := AgentReconcileRun{RunID: strconv.FormatInt(row.id, 10), TaskNo: row.taskNo, UserID: strconv.FormatInt(row.userID, 10),
			Status: row.status, CancelRequested: row.cancelRequested, Draws: []AgentReconcileDraw{}, Issues: []string{}}
		if !agentRunNoPattern.MatchString(item.TaskNo) {
			item.TaskNo = ""
			item.Issues = append(item.Issues, "run_identifier_invalid")
		}
		if !validAgentRunStatus(item.Status) {
			item.Status = "invalid"
			item.Issues = append(item.Issues, "run_status_invalid")
		}
		if err := inspectAgentReconcileUsage(ctx, tx, row, &item); err != nil {
			return nil, err
		}
		if err := inspectAgentReconcileDraws(ctx, tx, row, &item); err != nil {
			return nil, err
		}
		page.Runs = append(page.Runs, item)
		page.NextAfterRunID = strconv.FormatInt(row.id, 10)
	}
	return page, nil
}

func reconcileUint(value uint64) string { return strconv.FormatUint(value, 10) }
func reconcileInt(value int64) string   { return strconv.FormatInt(value, 10) }

func reconcileAdd(sum *big.Int, value uint64) { sum.Add(sum, new(big.Int).SetUint64(value)) }

func reconcileIssue(issues *[]string, code string) {
	for _, current := range *issues {
		if current == code {
			return
		}
	}
	*issues = append(*issues, code)
}

func reconcileDecimal(value string, signed bool) (*big.Int, error) {
	if value == "" || len(value) > 128 {
		return nil, ErrAgentReconcileUnavailable
	}
	for index, char := range value {
		if char == '-' && signed && index == 0 && len(value) > 1 {
			continue
		}
		if char < '0' || char > '9' {
			return nil, ErrAgentReconcileUnavailable
		}
	}
	number, ok := new(big.Int).SetString(value, 10)
	if !ok {
		return nil, ErrAgentReconcileUnavailable
	}
	return number, nil
}

func inspectAgentReconcileUsage(ctx context.Context, tx *sql.Tx, row agentReconcileRunRow, report *AgentReconcileRun) error {
	usage := AgentReconcileUsage{Currency: "USD", State: "recorded", InFlight: !AgentRunTerminal(row.status),
		RunInputTokens: reconcileUint(row.inputTokens), RunOutputTokens: reconcileUint(row.outputTokens), RunCostMicroUSD: reconcileUint(row.cost), Requests: []AgentReconcileUsageRequest{}}
	rows, err := tx.QueryContext(ctx, `SELECT u.request_seq,u.request_status,u.input_tokens,u.cached_input_tokens,u.output_tokens,
		u.input_price_per_million,u.cached_input_price_per_million,u.output_price_per_million,u.estimated_cost_microusd,u.currency,
		(u.user_id=r.user_id AND u.provider_code=r.provider_code AND u.model_id=r.model_id)
		FROM agent_model_usage u JOIN agent_runs r ON r.id=u.run_id WHERE u.run_id=? ORDER BY u.request_seq LIMIT ?`, row.id, agentReconcileMaxUsage+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	input, cached, output, cost, known := new(big.Int), new(big.Int), new(big.Int), new(big.Int), new(big.Int)
	truncated, invalid := false, false
	for rows.Next() {
		if len(usage.Requests) == agentReconcileMaxUsage {
			truncated = true
			break
		}
		var u AgentModelUsage
		var identity bool
		if err := rows.Scan(&u.RequestSeq, &u.RequestStatus, &u.InputTokens, &u.CachedInputTokens, &u.OutputTokens,
			&u.InputPricePerMillion, &u.CachedInputPricePerMillion, &u.OutputPricePerMillion, &u.EstimatedCostMicroUSD, &u.Currency, &identity); err != nil {
			return err
		}
		item := AgentReconcileUsageRequest{RequestSeq: u.RequestSeq, Status: u.RequestStatus, InputTokens: reconcileUint(u.InputTokens), CachedInputTokens: reconcileUint(u.CachedInputTokens), OutputTokens: reconcileUint(u.OutputTokens),
			InputPricePerMillion: reconcileUint(u.InputPricePerMillion), CachedInputPricePerMillion: reconcileUint(u.CachedInputPricePerMillion), OutputPricePerMillion: reconcileUint(u.OutputPricePerMillion), RecordedCostMicroUSD: reconcileUint(u.EstimatedCostMicroUSD), Issues: []string{}}
		if !identity || u.RequestSeq == 0 || u.Currency != "USD" {
			reconcileIssue(&item.Issues, "usage_identity_or_currency_invalid")
		}
		switch u.RequestStatus {
		case "usage_unknown":
			usage.UnknownRequests++
			if u.InputTokens != 0 || u.CachedInputTokens != 0 || u.OutputTokens != 0 || u.EstimatedCostMicroUSD != 0 {
				reconcileIssue(&item.Issues, "usage_unknown_has_amount")
			}
		case "success", "failed", "cancelled":
			estimate, err := EstimateAgentUsageCost(u)
			if err != nil {
				reconcileIssue(&item.Issues, "usage_calculation_invalid")
			} else {
				value := reconcileUint(estimate)
				item.RecomputedKnownCostMicroUSD = &value
				if u.Currency == "USD" && identity {
					reconcileAdd(known, estimate)
				}
				if estimate != u.EstimatedCostMicroUSD {
					reconcileIssue(&item.Issues, "usage_cost_mismatch")
				}
			}
		default:
			item.Status = "invalid"
			reconcileIssue(&item.Issues, "usage_status_invalid")
		}
		invalid = invalid || len(item.Issues) > 0
		reconcileAdd(input, u.InputTokens)
		reconcileAdd(cached, u.CachedInputTokens)
		reconcileAdd(output, u.OutputTokens)
		reconcileAdd(cost, u.EstimatedCostMicroUSD)
		usage.Requests = append(usage.Requests, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	usage.InputTokens, usage.CachedInputTokens, usage.OutputTokens = input.String(), cached.String(), output.String()
	usage.RecordedCostMicroUSD, usage.RecomputedKnownCostMicroUSD = cost.String(), known.String()
	if truncated {
		reconcileIssue(&report.Issues, "usage_rows_truncated")
		invalid = true
	} else {
		for _, part := range []struct {
			name string
			sum  *big.Int
			want uint64
		}{{"input_tokens", input, row.inputTokens}, {"output_tokens", output, row.outputTokens}, {"cost", cost, row.cost}} {
			if !part.sum.IsUint64() {
				reconcileIssue(&report.Issues, "usage_aggregate_overflow")
				invalid = true
			} else if part.sum.Uint64() != part.want {
				reconcileIssue(&report.Issues, fmt.Sprintf("run_usage_%s_mismatch", part.name))
				invalid = true
			}
		}
	}
	if !known.IsUint64() || !cached.IsUint64() {
		reconcileIssue(&report.Issues, "usage_aggregate_overflow")
		invalid = true
	}
	// Gaps in request_seq are not proof of lost billing. Local validation can
	// consume a sequence before RequestStarted=false prevents a usage insert.
	switch {
	case invalid:
		usage.State = "invalid"
	case usage.UnknownRequests > 0:
		usage.State = "usage_unknown"
	case usage.InFlight:
		usage.State = "in_flight"
	case len(usage.Requests) == 0:
		usage.State = "no_recorded_usage"
	}
	report.Usage = usage
	return nil
}
