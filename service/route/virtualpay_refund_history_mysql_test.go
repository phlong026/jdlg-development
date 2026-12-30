package route

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"service/component/virtualpay"
	"service/model"
)

// An unresolved debit owns exactly one refund number. A lost response must never release
// the debit or allow a second submission, even when a late receipt follows.
func TestRechargeRefundUnknownKeepsSingleDebitUntilVerifiedMySQL(t *testing.T) {
	deps, id := refundReviewFixture(t, model.RechargeSettlementVersionAtomic)
	db := deps.UserOrderModel.DB
	if _, err := db.Exec("DROP TRIGGER prohibit_debit"); err != nil {
		t.Fatal(err)
	}
	cfg := adminRefundEnabledConfig()
	var refundID string
	submits := 0
	deps.SubmitVirtualPayRefund = func(_ context.Context, _ string, req virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
		submits++
		refundID = req.RefundOrderID
		if req.OrderID != "guard-refund" || refundID == "" || req.RefundFee != 1000 || req.LeftFee != 1000 || req.Env != 1 || req.OpenID != "openid-41" {
			t.Fatal("refund did not bind the original order, environment and wallet")
		}
		return nil, context.DeadlineExceeded
	}
	check := func(want string) {
		t.Helper()
		var status string
		var stones, entries, debits int
		if err := db.QueryRow(`SELECT status,stones,(SELECT COUNT(*) FROM stone_records),
			(SELECT COUNT(*) FROM stone_records WHERE type='refund_deduct' AND user_id=u.id)
			FROM user_orders o JOIN users u ON u.id=o.user_id WHERE o.id=?`, id).Scan(&status, &stones, &entries, &debits); err != nil {
			t.Fatal(err)
		}
		if submits != 1 || status != want || stones != 150 || entries != 1 || debits != 1 {
			t.Fatalf("submits=%d status=%s balance=%d entries=%d debits=%d", submits, status, stones, entries, debits)
		}
	}
	result, err := refundVirtualPayRechargeOrder(t.Context(), cfg, deps, id, adminRefundInput{})
	if err != nil || result.RequestStatus != model.VirtualPayRefundStatusReserved || result.OutRefundNo != refundID || result.Status != "refunding" || !strings.Contains(result.Message, "待核对") {
		t.Fatalf("timeout not retained for reconciliation: %+v err=%v", result, err)
	}
	check("refunding")
	for _, state := range []virtualpay.OrderState{virtualpay.OrderStatePaying, virtualpay.OrderStateRefundFailed, virtualpay.OrderStateRefund, virtualpay.OrderStateRefund} {
		if previous, err := refundVirtualPayRechargeOrder(t.Context(), cfg, deps, id, adminRefundInput{}); err != nil || previous.OutRefundNo != refundID || previous.RequestStatus != model.VirtualPayRefundStatusReserved {
			t.Fatalf("accepted repeat refund: %v", err)
		}
		deps.QueryVirtualPayOrder = func(_ context.Context, _ string, req virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error) {
			if req.OutTradeNo != "guard-refund" || req.OpenID != "openid-41" || req.Env != 1 {
				t.Fatal("wrong order queried")
			}
			return &virtualpay.QueryOrderResponse{State: state}, nil
		}
		if got, err := verifyRefundingOrderAgainstWechat(t.Context(), cfg, deps, "guard-refund"); err != nil || got != state {
			t.Fatalf("verification state=%s err=%v", got, err)
		}
		check("refunding")
	}
	// A payment query cannot prove which refund succeeded. Only the matching
	// receipt can atomically release this hold into its final state.
	raw, err := json.Marshal(map[string]any{"Event": "xpay_refund_notify", "MchOrderId": "guard-refund", "OpenId": "openid-41", "MchRefundId": refundID, "WxOrderId": "wx-guard-payment", "WxRefundId": "wx-guard-refund", "RefundFee": 1000, "Env": 1, "RetCode": 0})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		r, err := extractInnerFields(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := dispatchXPayEvent(t.Context(), r, cfg, deps); err != nil || !r.RefundProcessed {
			t.Fatalf("matched receipt: %+v %v", r, err)
		}
		check("refunded")
	}
}
