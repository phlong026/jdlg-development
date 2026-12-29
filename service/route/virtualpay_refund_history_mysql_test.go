package route

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"service/component/virtualpay"
	"service/config"
	"service/model"
)

// Main uses one refund number per order. A lost response must never release
// the debit or allow a second submission, even when a late receipt follows.
func TestRechargeRefundUnknownKeepsSingleDebitUntilVerifiedMySQL(t *testing.T) {
	deps, id := refundReviewFixture(t, model.RechargeSettlementVersionAtomic)
	db := deps.UserOrderModel.DB
	if _, err := db.Exec("DROP TRIGGER prohibit_debit"); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	submits := 0
	deps.RefundVirtualPayOrder = func(_ context.Context, _ string, req virtualpay.RefundOrderRequest) (json.RawMessage, error) {
		submits++
		if req.OutTradeNo != "guard-refund" || req.OutRefundNo != "RFguard-refund" || req.RefundAmount != 100 || req.Env != 1 || req.OpenID != "openid-41" {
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
	if _, err := refundVirtualPayRechargeOrder(t.Context(), cfg, deps, id, "", ""); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout lost: %v", err)
	}
	check("refunding")
	for _, state := range []virtualpay.OrderState{virtualpay.OrderStatePaying, virtualpay.OrderStateRefundFailed, virtualpay.OrderStateRefund, virtualpay.OrderStateRefund} {
		if _, err := refundVirtualPayRechargeOrder(t.Context(), cfg, deps, id, "", ""); !isVirtualPayRefundBadRequest(err) {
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
		if state == virtualpay.OrderStateRefund {
			check("refunded")
		} else {
			check("refunding")
		}
	}
}
