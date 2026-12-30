package route

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"service/component/virtualpay"
	"service/config"
	"service/model"
)

func requireRefundData(t *testing.T, status int, envelope map[string]any) map[string]any {
	t.Helper()
	if status != http.StatusOK {
		t.Fatalf("refund HTTP status=%d response=%v", status, envelope)
	}
	data, ok := envelope["data"].(map[string]any)
	if !ok {
		t.Fatalf("refund response has no data object: %v", envelope)
	}
	return data
}

func callRefundData(t *testing.T, deps VirtualPayDeps, id int64, method, action, body string) map[string]any {
	t.Helper()
	status, envelope := adminRefundCall(t, deps, id, method, action, body)
	return requireRefundData(t, status, envelope)
}

func requireRefundWallet(t *testing.T, deps VirtualPayDeps, userID, want int64) {
	t.Helper()
	got, err := deps.UserModel.GetStones(userID)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("wallet=%d want=%d", got, want)
	}
}

func TestAdminRefundUnknownSubmitKeepsOneIntentAndOneDebit(t *testing.T) {
	deps, order, _ := adminRefundFixture(t)
	var calls atomic.Int32
	deps.SubmitVirtualPayRefund = func(context.Context, string, virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
		calls.Add(1)
		return nil, errors.New("fixture transport timeout")
	}

	first := callRefundData(t, deps, order.ID, http.MethodPost, "refund", `{"reason":"unknown-result"}`)
	second := callRefundData(t, deps, order.ID, http.MethodPost, "refund", `{"reason":"late-double-click"}`)

	if calls.Load() != 1 {
		t.Fatalf("unknown result was submitted %d times", calls.Load())
	}
	if first["out_refund_no"] != second["out_refund_no"] || first["request_status"] != model.VirtualPayRefundStatusReserved {
		t.Fatalf("second click did not return the original intent: first=%v second=%v", first, second)
	}
	requireRefundWallet(t, deps, order.UserID, 100)
}

func TestAdminRefundProcessingRetryReusesExactRequestOnce(t *testing.T) {
	deps, order, _ := adminRefundFixture(t)
	var mu sync.Mutex
	var requests []virtualpay.RefundOrderRequest
	deps.SubmitVirtualPayRefund = func(_ context.Context, _ string, req virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
		mu.Lock()
		requests = append(requests, req)
		call := len(requests)
		mu.Unlock()
		if call == 1 {
			return nil, &virtualpay.APIError{Code: 268490014, Message: "processing"}
		}
		return &virtualpay.RefundOrderResponse{
			RefundOrderID: req.RefundOrderID, RefundWxOrderID: "wx-refund-retry",
			PayOrderID: req.OrderID, PayWxOrderID: "wx-payment",
		}, nil
	}

	first := callRefundData(t, deps, order.ID, http.MethodPost, "refund", `{"reason":"keep-exact"}`)
	refundID := first["out_refund_no"].(string)
	if first["request_status"] != model.VirtualPayRefundStatusRetryable {
		t.Fatalf("processing response did not enable explicit retry: %v", first)
	}

	verified := callRefundData(t, deps, order.ID, http.MethodPost, "verify-refund", `{}`)
	if verified["can_retry"] != true || verified["out_refund_no"] != refundID {
		t.Fatalf("verification lost retry authority: %v", verified)
	}
	mu.Lock()
	if len(requests) != 1 {
		t.Fatalf("read-only verification submitted refund: %d calls", len(requests))
	}
	mu.Unlock()

	input := adminRefundInput{RetryOriginal: true, ExpectedRefundID: refundID}
	results := make(chan *virtualPayRefundResult, 2)
	errs := make(chan error, 2)
	var start sync.WaitGroup
	start.Add(1)
	for range 2 {
		go func() {
			start.Wait()
			result, err := refundVirtualPayRechargeOrder(context.Background(), adminRefundEnabledConfig(), deps, order.ID, input)
			results <- result
			errs <- err
		}()
	}
	start.Done()
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
		if result := <-results; result.OutRefundNo != refundID {
			t.Fatalf("retry changed refund ID: %+v", result)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("concurrent explicit retry issued %d total calls, want 2", len(requests))
	}
	if !reflect.DeepEqual(requests[0], requests[1]) {
		t.Fatalf("retry changed immutable request\nfirst=%+v\nretry=%+v", requests[0], requests[1])
	}
	requireRefundWallet(t, deps, order.UserID, 100)
}

func TestAdminRefundDefinitiveRejectionRequiresLatestPreviewForNewIntent(t *testing.T) {
	deps, order, _ := adminRefundFixture(t)
	var mu sync.Mutex
	var requests []virtualpay.RefundOrderRequest
	deps.SubmitVirtualPayRefund = func(_ context.Context, _ string, req virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, req)
		if len(requests) == 1 {
			return nil, &virtualpay.APIError{Code: 268490013, Message: "refund forbidden"}
		}
		return nil, errors.New("fixture second intent unknown")
	}

	released := callRefundData(t, deps, order.ID, http.MethodPost, "refund", `{"reason":"first"}`)
	previousID := released["out_refund_no"].(string)
	if released["request_status"] != model.VirtualPayRefundStatusReleased {
		t.Fatalf("definitive rejection did not release debit: %v", released)
	}
	requireRefundWallet(t, deps, order.UserID, 220)

	stale := callRefundData(t, deps, order.ID, http.MethodPost, "refund", `{"reason":"stale-double-click"}`)
	if stale["out_refund_no"] != previousID {
		t.Fatalf("stale click created another refund: %v", stale)
	}
	mu.Lock()
	if len(requests) != 1 {
		t.Fatalf("stale click reached provider: %d calls", len(requests))
	}
	mu.Unlock()

	preview := callRefundData(t, deps, order.ID, http.MethodGet, "refund-preview", "")
	if preview["previous_refund_id"] != previousID {
		t.Fatalf("fresh preview omitted released handoff: %v", preview)
	}
	newIntent := callRefundData(t, deps, order.ID, http.MethodPost, "refund",
		`{"reason":"fresh-preview","previous_refund_id":"`+previousID+`"}`)
	if newIntent["out_refund_no"] == previousID {
		t.Fatalf("fresh preview did not create a new intent: %v", newIntent)
	}
	mu.Lock()
	if len(requests) != 2 {
		t.Fatalf("fresh handoff issued %d provider calls, want 2", len(requests))
	}
	mu.Unlock()
	requireRefundWallet(t, deps, order.UserID, 100)
}

func TestAdminRefundSuccessReceiptMayArriveBeforeSubmitResponse(t *testing.T) {
	deps, order, _ := adminRefundFixture(t)
	deps.SubmitVirtualPayRefund = func(ctx context.Context, _ string, req virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
		retCode := 0
		receipt := &xpayInnerFields{
			Event: "xpay_refund_notify", OutTradeNo: req.OrderID, OpenID: req.OpenID,
			MchRefundID: req.RefundOrderID, WxRefundID: "wx-refund-early",
			RetCode: &retCode, RefundFee: refundNumber(req.RefundFee), Env: refundNumber(req.Env),
		}
		plain, err := json.Marshal(map[string]any{"Event": receipt.Event, "MchOrderId": req.OrderID, "OpenId": req.OpenID, "MchRefundId": req.RefundOrderID, "WxOrderId": "wx-payment", "WxRefundId": receipt.WxRefundID, "RetCode": retCode, "RefundFee": req.RefundFee})
		if err != nil {
			return nil, err
		}
		receipt, err = extractInnerFields(plain)
		if err != nil {
			return nil, err
		}
		if err := dispatchXPayEvent(ctx, receipt, &config.Config{}, deps); err != nil {
			return nil, err
		}
		return &virtualpay.RefundOrderResponse{
			RefundOrderID: req.RefundOrderID, RefundWxOrderID: "wx-refund-early",
			PayOrderID: req.OrderID, PayWxOrderID: "wx-payment",
		}, nil
	}

	result := callRefundData(t, deps, order.ID, http.MethodPost, "refund", `{"reason":"early-callback"}`)
	if result["status"] != "refunded" || result["request_status"] != model.VirtualPayRefundStatusCompleted {
		t.Fatalf("early success callback was not terminal: %v", result)
	}
	current, err := deps.UserOrderModel.GetByID(order.ID)
	if err != nil || current.Status != "refunded" {
		t.Fatalf("order=%+v err=%v", current, err)
	}
	requireRefundWallet(t, deps, order.UserID, 100)
}

func TestAdminRefundMismatchedReceiptDoesNotChangeReservedFunds(t *testing.T) {
	for _, mismatch := range []string{"payer", "missing payer", "environment", "amount", "missing payment id", "different payment id"} {
		t.Run(mismatch, func(t *testing.T) {
			deps, order, _ := adminRefundFixture(t)
			var request virtualpay.RefundOrderRequest
			deps.SubmitVirtualPayRefund = func(_ context.Context, _ string, req virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
				request = req
				return nil, errors.New("fixture unknown")
			}
			callRefundData(t, deps, order.ID, http.MethodPost, "refund", `{"reason":"mismatch"}`)

			retCode := 0
			receipt := &xpayInnerFields{
				Event: "xpay_refund_notify", OutTradeNo: order.OrderNo, OpenID: request.OpenID, WxOrderID: "wx-payment",
				MchRefundID: request.RefundOrderID, RetCode: &retCode,
				RefundFee: &request.RefundFee, Env: &request.Env,
			}
			switch mismatch {
			case "payer":
				receipt.OpenID = "other-payer"
			case "missing payment id":
				receipt.WxOrderID = ""
			case "different payment id":
				receipt.WxOrderID = "different"
			case "missing payer":
				receipt.OpenID = ""
			case "environment":
				receipt.Env = refundNumber(0)
			case "amount":
				receipt.RefundFee = refundNumber(request.RefundFee + 1)
			}
			if err := dispatchXPayEvent(context.Background(), receipt, &config.Config{}, deps); err != nil {
				t.Fatal(err)
			}
			attempt, err := deps.UserOrderModel.GetVirtualPayRefundAttempt(context.Background(), order.ID)
			if err != nil || attempt.Status != model.VirtualPayRefundStatusReserved {
				t.Fatalf("mismatched receipt changed attempt: %+v err=%v", attempt, err)
			}
			current, err := deps.UserOrderModel.GetByID(order.ID)
			if err != nil || current.Status != "refunding" {
				t.Fatalf("mismatched receipt changed order: %+v err=%v", current, err)
			}
			requireRefundWallet(t, deps, order.UserID, 100)
		})
	}
}

func TestAdminRefundBlocksReviewOrChangedOrderDuringRetry(t *testing.T) {
	for _, tc := range []struct{ name, change string }{
		{"manual review", "settlement_version=4"},
		{"changed environment", "xpay_env=0"},
		{"changed wallet amount", "amount=119"},
		{"changed payment amount", "amount_fen=1501"},
		{"changed payer", "openid='different-payer'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps, order, _ := adminRefundFixture(t)
			calls := 0
			deps.SubmitVirtualPayRefund = func(context.Context, string, virtualpay.RefundOrderRequest) (*virtualpay.RefundOrderResponse, error) {
				calls++
				return nil, &virtualpay.APIError{Code: 268490014, Message: "processing"}
			}
			original := callRefundData(t, deps, order.ID, http.MethodPost, "refund", `{"expected_refund_fee_fen":1350}`)
			refundID := original["out_refund_no"].(string)
			deps.GetAccessToken = func(string, string) (string, error) {
				if _, err := deps.UserOrderModel.DB.Exec("UPDATE user_orders SET "+tc.change+" WHERE id=?", order.ID); err != nil {
					t.Fatal(err)
				}
				return "fixture-token", nil
			}
			if _, err := refundVirtualPayRechargeOrder(t.Context(), adminRefundEnabledConfig(), deps, order.ID, adminRefundInput{RetryOriginal: true, ExpectedRefundID: refundID}); !isVirtualPayRefundBadRequest(err) {
				t.Fatalf("retry ignored changed order: %v", err)
			}
			attempt, err := deps.UserOrderModel.GetVirtualPayRefundAttempt(t.Context(), order.ID)
			if err != nil || attempt.RefundID != refundID || attempt.Status != model.VirtualPayRefundStatusRetryable || calls != 1 {
				t.Fatalf("changed original resubmitted: calls=%d attempt=%+v err=%v", calls, attempt, err)
			}
			requireRefundWallet(t, deps, order.UserID, 100)
		})
	}
}
