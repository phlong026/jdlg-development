package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"math/big"
)

// JSON projection extracts only the existing accounting envelopes. In
// particular, neither request prompts nor private output manifests enter this
// reader. Invalid JSON is reported as an issue rather than aborting the page.
const agentReconcileDrawColumns = `id,task_no,user_id,status,COALESCE(agent_tool_call_id,''),COALESCE(agent_dispatch_state,''),stones_used,api_cost,
	SUBSTRING(CASE WHEN JSON_VALID(request_payload) THEN JSON_EXTRACT(request_payload,'$.agent_billing') END,1,4097),
	COALESCE(result_payload<>'',FALSE),COALESCE(JSON_VALID(result_payload),FALSE),
	SUBSTRING(CASE WHEN JSON_VALID(result_payload) THEN JSON_OBJECT(
		'requested_count',JSON_EXTRACT(result_payload,'$.requested_count'),
		'generated_count',JSON_EXTRACT(result_payload,'$.generated_count'),
		'charged_stones',JSON_EXTRACT(result_payload,'$.charged_stones'),
		'refunded_stones',JSON_EXTRACT(result_payload,'$.refunded_stones'),
		'stones_used',JSON_EXTRACT(result_payload,'$.stones_used'),
		'settlement_status',JSON_EXTRACT(result_payload,'$.settlement_status')) END,1,2049),
	(agent_dispatched_at IS NOT NULL AND agent_dispatched_at<CURRENT_TIMESTAMP(3)-INTERVAL 30 MINUTE)`

type agentReconcileDrawRow struct {
	id, userID                int64
	taskNo, status, execution string
	dispatch                  string
	net                       uint64
	apiCost, billing, result  sql.NullString
	hasResult, resultValid    bool
	stale                     bool
}

type agentReconcileSettlement struct {
	Requested *int64 `json:"requested_count"`
	Generated *int64 `json:"generated_count"`
	Charged   *int64 `json:"charged_stones"`
	Refunded  *int64 `json:"refunded_stones"`
	Net       *int64 `json:"stones_used"`
	Status    string `json:"settlement_status"`
}

func inspectAgentReconcileDraws(ctx context.Context, tx *sql.Tx, run agentReconcileRunRow, report *AgentReconcileRun) error {
	rows, err := tx.QueryContext(ctx, "SELECT "+agentReconcileDrawColumns+" FROM ai_tasks WHERE agent_run_id=? ORDER BY id LIMIT ?", run.id, agentReconcileMaxDraws+1)
	if err != nil {
		return err
	}
	var children []agentReconcileDrawRow
	for rows.Next() {
		var child agentReconcileDrawRow
		if err := rows.Scan(&child.id, &child.taskNo, &child.userID, &child.status, &child.execution, &child.dispatch, &child.net, &child.apiCost,
			&child.billing, &child.hasResult, &child.resultValid, &child.result, &child.stale); err != nil {
			rows.Close()
			return err
		}
		children = append(children, child)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(children) > agentReconcileMaxDraws {
		children = children[:agentReconcileMaxDraws]
		reconcileIssue(&report.Issues, "draw_rows_truncated")
	}
	requested := int64(0)
	for _, child := range children {
		item, count, err := inspectAgentReconcileDraw(ctx, tx, run, child)
		if err != nil {
			return err
		}
		requested += count // validated counts are 1..3 and the row count is bounded
		report.Draws = append(report.Draws, item)
	}
	if requested > 3 {
		reconcileIssue(&report.Issues, "run_draw_image_budget_exceeded")
	}
	return nil
}

func inspectAgentReconcileDraw(ctx context.Context, tx *sql.Tx, run agentReconcileRunRow, row agentReconcileDrawRow) (AgentReconcileDraw, int64, error) {
	item := AgentReconcileDraw{TaskNo: row.taskNo, Status: row.status, DispatchState: row.dispatch, NetStones: reconcileUint(row.net),
		ChargedStones: "", RefundedStones: "", APICostCurrency: "CNY", APICostBasis: "not_recorded", Issues: []string{}}
	validIdentity := aiDrawAgentTaskPattern.MatchString(row.taskNo) && aiDrawExecutionPattern.MatchString(row.execution) && row.taskNo == AgentDrawTaskNo(row.execution) && row.userID == run.userID
	if !validIdentity {
		reconcileIssue(&item.Issues, "draw_binding_invalid")
	}
	if !aiDrawAgentTaskPattern.MatchString(row.taskNo) {
		item.TaskNo = ""
	}
	switch item.Status {
	case "pending", "processing", "running", "success", "failed", "cancelled":
	default:
		item.Status = "invalid"
		reconcileIssue(&item.Issues, "draw_status_invalid")
	}
	switch item.DispatchState {
	case "queued", "request_sent", "uncertain", "resolved":
	default:
		item.DispatchState = "invalid"
		reconcileIssue(&item.Issues, "draw_dispatch_invalid")
	}
	if row.apiCost.Valid {
		amount, err := reconcileDecimal(row.apiCost.String, false)
		if err != nil || !amount.IsUint64() {
			reconcileIssue(&item.Issues, "draw_api_cost_invalid")
		} else {
			value := amount.String()
			item.StoredAPICostFen = &value
			// This is a persisted model-based estimate in CNY fen, not a provider
			// invoice. Never apply today's price map or convert it to micro-USD.
			item.APICostBasis = "stored_model_estimate_not_invoice"
		}
	}
	var snapshot aiDrawBillingSnapshot
	validSnapshot := row.billing.Valid && len(row.billing.String) <= 4096
	if validSnapshot {
		// Reuse the writer's frozen billing validation without loading the full
		// request payload or consulting today's ai_pricing row.
		task := &AIDrawTask{AITask: AITask{RequestPayload: `{"agent_billing":` + row.billing.String + `}`}, AgentRunID: &run.id}
		var err error
		snapshot, err = aiDrawSnapshot(task)
		validSnapshot = err == nil
	}
	if !validSnapshot {
		reconcileIssue(&item.Issues, "draw_billing_snapshot_invalid")
	} else {
		item.RequestedCount = snapshot.RequestedCount
		item.ChargedStones = reconcileInt(snapshot.ChargedStones)
	}
	var settlement agentReconcileSettlement
	validSettlement := !row.hasResult
	if row.hasResult {
		validSettlement = row.resultValid && row.result.Valid && len(row.result.String) <= 2048 && json.Unmarshal([]byte(row.result.String), &settlement) == nil &&
			settlement.Requested != nil && settlement.Generated != nil && settlement.Charged != nil && settlement.Refunded != nil && settlement.Net != nil &&
			*settlement.Generated >= 0 && *settlement.Generated <= 3 && *settlement.Refunded >= 0 && *settlement.Net >= 0 &&
			(settlement.Status == "success" || settlement.Status == "failed" || settlement.Status == "uncertain")
		if validSettlement {
			item.GeneratedCount = *settlement.Generated
			item.RefundedStones = reconcileInt(*settlement.Refunded)
		} else {
			reconcileIssue(&item.Issues, "draw_settlement_invalid")
		}
	} else {
		item.RefundedStones = "0"
	}
	if validSnapshot && validSettlement {
		refund := int64(0)
		if row.hasResult {
			refund = *settlement.Refunded
			if *settlement.Requested != snapshot.RequestedCount || *settlement.Charged != snapshot.ChargedStones || *settlement.Generated > snapshot.RequestedCount || uint64(*settlement.Net) != row.net {
				reconcileIssue(&item.Issues, "draw_settlement_amount_mismatch")
			}
		}
		if refund > snapshot.ChargedStones || row.net != uint64(snapshot.ChargedStones-refund) {
			reconcileIssue(&item.Issues, "draw_net_stones_mismatch")
		}
		expectedRefund := int64(0)
		switch row.status {
		case "success":
			if !row.hasResult || item.GeneratedCount < 1 || item.GeneratedCount > snapshot.RequestedCount || settlement.Status != "success" {
				reconcileIssue(&item.Issues, "draw_success_count_invalid")
			} else {
				expectedRefund = snapshot.UnitStones * (snapshot.RequestedCount - item.GeneratedCount)
			}
		case "failed", "cancelled":
			expectedRefund = snapshot.ChargedStones
			if !row.hasResult || item.GeneratedCount != 0 || settlement.Status != "failed" {
				reconcileIssue(&item.Issues, "draw_failure_settlement_invalid")
			}
		default:
			// request_sent/uncertain retain the entire charge, even if some
			// images already exist or the parent Run has requested cancellation.
		}
		if refund != expectedRefund {
			reconcileIssue(&item.Issues, "draw_refund_amount_mismatch")
		}
	}
	item.SettlementState = "invalid"
	switch {
	case row.dispatch == "resolved" && aiDrawTerminal(row.status):
		item.SettlementState = "settled"
		if row.status == "success" && validSnapshot && item.GeneratedCount < snapshot.RequestedCount {
			item.SettlementState = "partial_success"
		}
	case row.dispatch == "queued" && (row.status == "pending" || row.status == "processing"):
		item.SettlementState = "queued"
		if row.hasResult {
			reconcileIssue(&item.Issues, "draw_dispatch_settlement_mismatch")
		}
	case row.dispatch == "request_sent" && row.status == "processing":
		item.SettlementState = "in_flight"
		item.NeedsReconciliation = row.stale || run.cancelRequested
		if run.cancelRequested {
			item.SettlementState = "cancel_requested_in_flight"
		}
		if row.stale {
			reconcileIssue(&item.Issues, "draw_dispatch_stale")
		}
	case row.dispatch == "uncertain" && row.status == "processing":
		item.SettlementState, item.NeedsReconciliation = "uncertain", true
		if run.cancelRequested {
			item.SettlementState = "cancel_requested_uncertain"
		}
		if !row.hasResult || !validSettlement || settlement.Status != "uncertain" {
			reconcileIssue(&item.Issues, "draw_dispatch_settlement_mismatch")
		}
	default:
		reconcileIssue(&item.Issues, "draw_dispatch_settlement_mismatch")
	}
	if validIdentity {
		var steps int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_run_steps WHERE run_id=? AND tool_call_id=? AND child_task_no=? AND tool_name='generate_image'`, run.id, row.execution, row.taskNo).Scan(&steps); err != nil {
			return item, 0, err
		}
		if steps != 1 {
			reconcileIssue(&item.Issues, "draw_step_link_mismatch")
		}
	}
	if err := inspectAgentReconcileDrawLedger(ctx, tx, run.userID, row, snapshot, validSnapshot, &item); err != nil {
		return item, 0, err
	}
	if len(item.Issues) > 0 {
		item.NeedsReconciliation = true
	}
	return item, item.RequestedCount, nil
}

func inspectAgentReconcileDrawLedger(ctx context.Context, tx *sql.Tx, userID int64, row agentReconcileDrawRow, snapshot aiDrawBillingSnapshot, validSnapshot bool, report *AgentReconcileDraw) error {
	for _, part := range []struct {
		kind, remark, code string
		count              *int64
		amount             *string
		want               string
		wantCount          int64
	}{
		{"consume", row.taskNo, "consume", &report.ConsumeRecordCount, &report.ConsumeRecordStones, report.ChargedStones, 1},
		{"task", "AI refund " + row.taskNo, "refund", &report.RefundRecordCount, &report.RefundRecordStones, report.RefundedStones, 0},
	} {
		var raw string
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*),COALESCE(SUM(amount),0) FROM stone_records WHERE user_id=? AND type=? AND remark=?", userID, part.kind, part.remark).Scan(part.count, &raw); err != nil {
			return err
		}
		amount, err := reconcileDecimal(raw, false)
		if err != nil {
			return err
		}
		*part.amount = amount.String()
		if !amount.IsInt64() {
			reconcileIssue(&report.Issues, "draw_ledger_overflow")
		}
		if part.code == "refund" && part.want != "" && part.want != "0" {
			part.wantCount = 1
		}
		if validSnapshot && part.want != "" {
			if *part.count != part.wantCount {
				reconcileIssue(&report.Issues, "draw_"+part.code+"_record_count_mismatch")
			}
			if amount.String() != part.want {
				reconcileIssue(&report.Issues, "draw_"+part.code+"_ledger_mismatch")
			}
		}
	}
	// The original order remains the negative initial charge. Refunds live in
	// stone_records, not in a replacement or second user_orders row.
	rows, err := tx.QueryContext(ctx, `SELECT user_id,order_no,type,order_category,amount,status,description,COALESCE(business_key,'')
		FROM user_orders WHERE order_no=? OR business_key=? ORDER BY id LIMIT 3`, "AI"+row.taskNo, "agent_draw:"+row.execution)
	if err != nil {
		return err
	}
	defer rows.Close()
	total := new(big.Int)
	for rows.Next() {
		var owner, amount int64
		var number, kind, category, status, description, key string
		if err := rows.Scan(&owner, &number, &kind, &category, &amount, &status, &description, &key); err != nil {
			return err
		}
		report.OrderCount++
		total.Add(total, big.NewInt(amount))
		if owner != userID || number != "AI"+row.taskNo || kind != "consume" || category != "ai" || status != "success" || description != row.taskNo || key != "agent_draw:"+row.execution {
			reconcileIssue(&report.Issues, "draw_order_binding_mismatch")
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	report.OriginalOrderStones = total.String()
	if report.OrderCount != 1 {
		reconcileIssue(&report.Issues, "draw_order_count_mismatch")
	}
	if !total.IsInt64() {
		reconcileIssue(&report.Issues, "draw_ledger_overflow")
	}
	if validSnapshot && total.Cmp(new(big.Int).Neg(big.NewInt(snapshot.ChargedStones))) != 0 {
		reconcileIssue(&report.Issues, "draw_order_amount_mismatch")
	}
	return nil
}
