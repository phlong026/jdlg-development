package route

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync/atomic"

	"github.com/gin-gonic/gin"
	"service/component/wechatpay"
	"service/config"
	"service/model"
	"testing"
	"time"
)

func withdrawalFixture(t *testing.T) (*certificationFixture, *config.Config, *model.UserRedisModel, *model.StoneRecordModel) {
	t.Helper()
	f := newCertificationFixture(t, true)
	f.seed(t, 1, "approved")
	wallet := model.NewUserRedisModel(f.db, nil)
	records := model.NewStoneRecordModel(f.db)
	for _, init := range []func() error{wallet.InitStonesColumn, records.InitTable, f.orders.InitWithdrawalTransfers} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	f.exec(t, "UPDATE users SET stones=100000 WHERE id=1")
	cfg := &config.Config{}
	cfg.WechatPay.Enabled = true
	cfg.WechatPay.WithdrawEnabled = true
	cfg.WechatPay.WithdrawStoneToFen = 10
	cfg.WechatPay.WithdrawMinFen = 100
	cfg.WechatPay.TransferSceneId = "1000"
	cfg.WechatPay.MchID = "merchant"
	cfg.Wechat.AppID = "app"
	group := f.router.Group("/withdraw", func(c *gin.Context) { c.Set("code_session", &model.CodeSession{UserID: 1}) })
	p := testWithdrawalProcessor(f, wallet, records)
	registerWithdrawalRoute(group, cfg, f.users, p)
	return f, cfg, wallet, records
}

func TestWithdrawalAmountMySQL(t *testing.T) {
	f, cfg, _, _ := withdrawalFixture(t)
	// Force rollback before any provider call if an invalid amount slips through.
	f.exec(t, "CREATE TRIGGER stop_transfer BEFORE INSERT ON user_orders FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='stop'")
	for _, test := range []struct {
		amount, ratio int64
		status        int
	}{{90, 10, 400}, {101, 10, 400}, {100010, 10, 400}, {100, 0, 503}, {100, -1, 503}} {
		cfg.WechatPay.WithdrawStoneToFen = test.ratio
		w := f.post("/withdraw/wechatpay/withdraw", fmt.Sprintf(`{"amount_fen":%d,"expected_stones":10,"request_id":"testamountrequest001"}`, test.amount))
		if w.Code != test.status {
			t.Errorf("amount=%d ratio=%d HTTP=%d want=%d", test.amount, test.ratio, w.Code, test.status)
		}
	}
	f.check(t, "SELECT stones FROM users WHERE id=1", "100000")
	f.check(t, "SELECT COUNT(*) FROM stone_records", "0")
}

func TestWithdrawalHourlyLimitMySQL(t *testing.T) {
	f, _, wallet, records := withdrawalFixture(t)
	reserve := func(n int, amount int64) error {
		_, err := f.cert.ReserveWithdrawal(testWithdrawal(fmt.Sprintf("WD%d", n), amount), 10, 100, wallet, records, f.orders)
		return err
	}
	ready := make(chan struct{})
	results := make(chan error, 10)
	for i := 0; i < 10; i++ {
		go func() { <-ready; results <- reserve(i, 25000) }()
	}
	close(ready)
	wins := 0
	for i := 0; i < 10; i++ {
		if err := <-results; err == nil {
			wins++
		} else if !errors.Is(err, model.ErrWithdrawalLimit) {
			t.Errorf("wrong decline reason %v", err)
		}
	}
	if wins != 4 {
		t.Errorf("accepted %d of 10 x 25000 fen", wins)
	}
	f.check(t, "SELECT CONCAT(COUNT(*),':',SUM(amount_fen)) FROM user_orders WHERE type='withdraw'", "4:100000")
	f.check(t, "SELECT stones FROM users WHERE id=1", "90000")
	f.exec(t, "UPDATE user_orders SET user_deleted=1")
	if err := reserve(11, 100); err == nil {
		t.Error("hidden orders bypassed limit")
	}
	f.exec(t, "UPDATE user_orders SET created_at=NOW()-INTERVAL 61 MINUTE")
	if err := reserve(12, 100000); err != nil {
		t.Fatal(err)
	}
	f.check(t, "SELECT stones FROM users WHERE id=1", "80000")
}

func testWithdrawal(number string, amount int64) model.WithdrawalTransfer {
	return model.WithdrawalTransfer{OrderNo: number, RequestID: "local-test-request-" + number, Stones: amount / 10, UserID: 1, OpenID: "fixture", AppID: "app", MerchantID: "merchant", SceneID: "1000", AmountFen: amount}
}

func TestWithdrawalNoFrozenEvidenceMySQL(t *testing.T) {
	f, _, wallet, records := withdrawalFixture(t)
	if err := f.orders.Create(1, "legacy", "withdraw", -10, "pending", "legacy", "legacy"); err != nil {
		t.Fatal(err)
	}
	w := testWithdrawal("legacy", 100)
	w.BillNo = "fake"
	w.State = "FAIL"
	if err := f.cert.ApplyWithdrawalReceipt(w, wallet, records); err == nil {
		t.Error("released legacy funds without a receipt or frozen evidence")
	}
	f.check(t, "SELECT status FROM user_orders WHERE order_no='legacy'", "pending")
	f.check(t, "SELECT stones FROM users WHERE id=1", "100000")
	f.check(t, "SELECT COUNT(*) FROM stone_records", "0")
}

func TestWithdrawalProtectedStateMySQL(t *testing.T) {
	f, _, wallet, records := withdrawalFixture(t)
	for i, write := range []func(string, int64) error{
		func(no string, id int64) error { return f.orders.UpdateStatus(no, "success") },
		func(no string, id int64) error { return f.orders.UpdateStatusByID(id, "failed") },
		func(no string, id int64) error { return f.orders.CancelPendingByID(1, id) },
	} {
		no := fmt.Sprintf("WDPROTECTED%d", i)
		if _, err := f.cert.ReserveWithdrawal(testWithdrawal(no, 100), 10, 100, wallet, records, f.orders); err != nil {
			t.Fatal(err)
		}
		order, err := f.orders.GetByOrderNo(no)
		if err != nil {
			t.Fatal(err)
		}
		if err := write(no, order.ID); err == nil {
			t.Errorf("generic status write #%d succeeded", i)
		}
	}
	f.check(t, "SELECT COUNT(*) FROM user_orders WHERE type='withdraw' AND status='pending'", "3")
}

func testWithdrawalProcessor(f *certificationFixture, wallet *model.UserRedisModel, records *model.StoneRecordModel) *withdrawalProcessor {
	return &withdrawalProcessor{cert: f.cert, orders: f.orders, wallet: wallet, records: records, merchant: "merchant", create: func(context.Context, model.WithdrawalTransfer) (*wechatpay.TransferBillResponse, error) {
		panic("unexpected transfer attempt")
	}}
}

const withdrawBody = `{"amount_fen":100,"expected_stones":10,"request_id":"withdraw-request01"}`
const withdrawalPath = "/pay/wechatpay/withdraw"

func withdrawalRoutes(t *testing.T) (*certificationFixture, *config.Config, *withdrawalProcessor) {
	t.Helper()
	f, cfg, wallet, records := withdrawalFixture(t)
	p := testWithdrawalProcessor(f, wallet, records)
	registerWithdrawalRoute(f.router.Group("/pay", func(c *gin.Context) { c.Set("code_session", &model.CodeSession{UserID: 1}) }), cfg, f.users, p)
	registerWithdrawalRoute(f.router.Group("/other", func(c *gin.Context) { c.Set("code_session", &model.CodeSession{UserID: 2}) }), cfg, f.users, p)
	return f, cfg, p
}

func TestWithdrawalConfirmationMySQL(t *testing.T) {
	f, cfg, p := withdrawalRoutes(t)
	for _, body := range []string{`{"amount_fen":100}`, `{"amount_fen":100,"request_id":"withdraw-request01"}`, `{"amount_fen":100,"expected_stones":10}`, `{"amount_fen":100,"request_id":"short","expected_stones":10}`, `{"amount_fen":100,"request_id":"withdraw-request01","expected_stones":9}`} {
		data := certResult(t, f.post(withdrawalPath, body), 409)
		if data["reason"] != "consent_required" {
			t.Errorf("wrong error %v", data)
		}
	}
	cfg.WechatPay.WithdrawStoneToFen = 20
	certResult(t, f.post(withdrawalPath, withdrawBody), 409)
	cfg.WechatPay.WithdrawStoneToFen = 10
	cfg.WechatPay.WithdrawEnabled = false
	certResult(t, f.post(withdrawalPath, withdrawBody), 400)
	cfg.WechatPay.WithdrawEnabled = true
	p.merchant = ""
	certResult(t, f.post(withdrawalPath, withdrawBody), 503)
	f.check(t, "SELECT COUNT(*) FROM user_orders", "0")
	f.check(t, "SELECT COUNT(*) FROM withdrawal_transfers", "0")
	f.check(t, "SELECT stones FROM users WHERE id=1", "100000")
}

func TestWithdrawalReplayMySQL(t *testing.T) {
	f, cfg, p := withdrawalRoutes(t)
	var calls atomic.Int32
	p.create = func(ctx context.Context, w model.WithdrawalTransfer) (*wechatpay.TransferBillResponse, error) {
		calls.Add(1)
		if _, ok := ctx.Deadline(); !ok || w.OpenID != "fixture" || w.Stones != 10 || w.AmountFen != 100 || w.MerchantID != "merchant" || w.AppID != "app" {
			t.Error("incomplete transfer")
		}
		return &wechatpay.TransferBillResponse{OutBillNo: w.OrderNo, TransferBillNo: "bill", State: "SUCCESS"}, nil
	}
	responses := make(chan *httptest.ResponseRecorder, 10)
	ready := make(chan struct{})
	for i := 0; i < 10; i++ {
		go func() { <-ready; responses <- f.post(withdrawalPath, withdrawBody) }()
	}
	close(ready)
	var number string
	for i := 0; i < 10; i++ {
		w := <-responses
		if w.Code != 200 && w.Code != 409 {
			t.Fatalf("replay HTTP %d", w.Code)
		}
		data := certResult(t, w, w.Code)
		if (w.Code == 200 && data["state"] != "SUCCESS") || (w.Code == 409 && data["state"] != "REVIEW") {
			t.Fatalf("replay result %v", data)
		}
		no, ok := data["order_no"].(string)
		if !ok || no == "" || number != "" && number != no {
			t.Fatalf("new number on replay %v", data)
		}
		number = no
	}
	if calls.Load() != 1 {
		t.Fatalf("created %d transfers", calls.Load())
	}
	f.check(t, "SELECT COUNT(*) FROM user_orders WHERE type='withdraw' AND status='success' AND completed_at IS NOT NULL", "1")
	f.check(t, "SELECT stones FROM users WHERE id=1", "99990")
	f.check(t, "SELECT COUNT(*) FROM stone_records", "1")
	f.exec(t, "UPDATE certification_applications SET refund_review=1")
	f.exec(t, "UPDATE users SET openid='changed' WHERE id=1")
	cfg.WechatPay.WithdrawStoneToFen = 20
	data := certResult(t, f.post(withdrawalPath, withdrawBody), 200)
	if data["order_no"] != number || data["state"] != "SUCCESS" || data["expected_stones"] != float64(10) {
		t.Errorf("wrong replay %v", data)
	}
	for _, body := range []string{strings.Replace(withdrawBody, "100", "200", 1), strings.Replace(withdrawBody, `stones":10`, `stones":20`, 1)} {
		data = certResult(t, f.post(withdrawalPath, body), 409)
		if data["reason"] != "request_conflict" {
			t.Errorf("price conflict %v", data)
		}
	}
	cfg.VirtualPay.Enabled = true
	certResult(t, f.post(withdrawalPath, withdrawBody), 403)
	data = certResult(t, f.certGet(withdrawalPath+"/status?request_id=withdraw-request01", ""), 200)
	if data["order_no"] != number || data["state"] != "SUCCESS" {
		t.Error("missing read-only recovery")
	}
	certResult(t, f.certGet("/other/wechatpay/withdraw/status?request_id=withdraw-request01", ""), 404)
	if calls.Load() != 1 {
		t.Fatal("reissued a prior transfer")
	}
}

func TestWithdrawalProviderResponsesMySQL(t *testing.T) {
	for _, tc := range []struct {
		state          string
		status         int
		order, balance string
	}{
		{"SUCCESS", 200, "success", "99990"}, {"WAIT_USER_CONFIRM", 200, "pending", "99990"}, {"ACCEPTED", 200, "pending", "99990"}, {"TRANSFERING", 200, "pending", "99990"}, {"PROCESSING", 200, "pending", "99990"}, {"FAIL", 502, "failed", "100000"}, {"CANCELLED", 502, "failed", "100000"}, {"timeout", 409, "pending", "99990"}, {"wrong_order", 409, "pending", "99990"}, {"unknown", 409, "pending", "99990"},
	} {
		t.Run(tc.state, func(t *testing.T) {
			f, _, p := withdrawalRoutes(t)
			calls := 0
			p.create = func(ctx context.Context, w model.WithdrawalTransfer) (*wechatpay.TransferBillResponse, error) {
				calls++
				if tc.state == "timeout" {
					return nil, context.DeadlineExceeded
				}
				no := w.OrderNo
				if tc.state == "wrong_order" {
					no = "other"
				}
				pkg := "package"
				return &wechatpay.TransferBillResponse{OutBillNo: no, TransferBillNo: "bill", State: tc.state, PackageInfo: &pkg}, nil
			}
			first := certResult(t, f.post(withdrawalPath, withdrawBody), tc.status)
			second := certResult(t, f.post(withdrawalPath, withdrawBody), tc.status)
			if calls != 1 || first["order_no"] == nil || first["order_no"] != second["order_no"] {
				t.Errorf("reissued on %s", tc.state)
			}
			if tc.state == "WAIT_USER_CONFIRM" && first["package_info"] != "package" {
				t.Error("missing package")
			}
			if tc.status == 409 {
				f.check(t, "SELECT provider_state FROM withdrawal_transfers", "REVIEW")
				certResult(t, f.post(withdrawalPath, strings.Replace(withdrawBody, "request01", "request02", 1)), 409)
				if calls != 1 {
					t.Error("new request charged during ambiguity")
				}
			}
			f.check(t, "SELECT status FROM user_orders", tc.order)
			f.check(t, "SELECT stones FROM users WHERE id=1", tc.balance)
		})
	}
}

func TestWithdrawalReceiptAtomicMySQL(t *testing.T) {
	f, _, wallet, records := withdrawalFixture(t)
	w := testWithdrawal("WDREVERSE", 100)
	if _, err := f.cert.ReserveWithdrawal(w, 10, 100, wallet, records, f.orders); err != nil {
		t.Fatal(err)
	}
	w.BillNo = "wx"
	w.State = "ACCEPTED"
	if err := f.cert.ApplyWithdrawalReceipt(w, wallet, records); err != nil {
		t.Fatal(err)
	}
	w.State = "FAIL"
	for _, trigger := range []string{"UPDATE ON withdrawal_transfers", "UPDATE ON user_orders", "UPDATE ON users", "INSERT ON stone_records"} {
		f.exec(t, "CREATE TRIGGER stop_release BEFORE "+trigger+" FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='stop'")
		if err := f.cert.ApplyWithdrawalReceipt(w, wallet, records); err == nil {
			t.Errorf("release despite %s", trigger)
		}
		f.check(t, "SELECT provider_state FROM withdrawal_transfers", "ACCEPTED")
		f.check(t, "SELECT status FROM user_orders", "pending")
		f.check(t, "SELECT stones FROM users WHERE id=1", "99990")
		f.check(t, "SELECT COUNT(*) FROM stone_records", "1")
		f.exec(t, "DROP TRIGGER stop_release")
	}
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		go func() { results <- f.cert.ApplyWithdrawalReceipt(w, wallet, records) }()
	}
	for i := 0; i < 8; i++ {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	f.check(t, "SELECT COUNT(*) FROM stone_records", "2")
	f.check(t, "SELECT stones FROM users WHERE id=1", "100000")
	f.check(t, "SELECT COUNT(*) FROM withdrawal_transfers WHERE provider_state='FAIL' AND next_check_at IS NULL", "1")
	w.State = "SUCCESS"
	if !errors.Is(f.cert.ApplyWithdrawalReceipt(w, wallet, records), model.ErrWithdrawalReview) {
		t.Fatal("conflicting terminal receipt changed outcome")
	}
	if err := f.orders.MarkWithdrawalReview(context.Background(), w.OrderNo); err != nil {
		t.Fatal(err)
	}
	f.check(t, "SELECT provider_state FROM withdrawal_transfers", "FAIL")
	f.check(t, "SELECT status FROM user_orders", "failed")
}

func TestWithdrawalAmbiguousInputMySQL(t *testing.T) {
	f, _, p := withdrawalRoutes(t)
	calls := 0
	p.create = func(context.Context, model.WithdrawalTransfer) (*wechatpay.TransferBillResponse, error) {
		calls++
		return nil, context.DeadlineExceeded
	}
	for _, raw := range []string{
		strings.Replace(withdrawBody, `"amount_fen":100`, `"amount_fen":200,"amount_fen":100`, 1),
		strings.Replace(withdrawBody, `"amount_fen":100`, `"AMOUNT_fen":200,"amount_fen":100`, 1),
		strings.Replace(withdrawBody, `"expected_stones":10`, `"expected_ſtones":20,"expected_stones":10`, 1),
		strings.Replace(withdrawBody, `"request_id"`, `"request_id":"another-request-id","request_id"`, 1),
		withdrawBody + "{}",
	} {
		w := f.post(withdrawalPath, raw)
		if w.Code != 400 {
			t.Errorf("ambiguous input HTTP %d", w.Code)
		}
	}
	if calls != 0 {
		t.Errorf("submitted %d ambiguous transfers", calls)
	}
	f.check(t, "SELECT COUNT(*) FROM user_orders", "0")
}

func TestCertificationAmbiguousPrepareMySQL(t *testing.T) {
	f, _, _ := certQuoteFixture(t, 245, nil)
	apply := certResult(t, f.post("/quote/certification/apply", certApplyBody), 200)
	body := fmt.Sprintf(`{"code":"fake","plan_type":"certification","application_id":1,"product_id":"cert_designer","order_no":%q,"amount_fen":200,"AMOUNT_FEN":245}`, apply["order_no"])
	if w := f.post("/quote/virtualpay/prepare", body); w.Code != 400 {
		t.Errorf("ambiguous confirmation HTTP %d", w.Code)
	}
	f.check(t, "SELECT COUNT(*) FROM user_orders WHERE settlement_version=7 AND openid IS NULL", "1")
}

func queriedWithdrawal(w model.WithdrawalTransfer, state string) *wechatpay.TransferBillResponse {
	return &wechatpay.TransferBillResponse{OutBillNo: w.OrderNo, TransferBillNo: "bill" + w.OrderNo, MerchantID: w.MerchantID, AppID: w.AppID, OpenID: w.OpenID, AmountFen: w.AmountFen, State: state}
}

func TestWithdrawalCompensationMySQL(t *testing.T) {
	f, cfg, p := withdrawalRoutes(t)
	var original model.WithdrawalTransfer
	var creates, queries atomic.Int32
	p.create = func(ctx context.Context, w model.WithdrawalTransfer) (*wechatpay.TransferBillResponse, error) {
		creates.Add(1)
		original = w
		return nil, context.DeadlineExceeded
	}
	certResult(t, f.post(withdrawalPath, withdrawBody), 409)
	cfg.VirtualPay.Enabled = true
	cfg.WechatPay.WithdrawEnabled = false
	cfg.WechatPay.WithdrawStoneToFen = 100
	cfg.Wechat.AppID = "future"
	f.exec(t, "UPDATE users SET openid='replacement' WHERE id=1")
	f.exec(t, "UPDATE certification_applications SET refund_review=1")
	// This old bill has no frozen evidence and must not be queried or refunded.
	if err := f.orders.Create(1, "WDLEGACY", "withdraw", -80, "pending", "legacy", "legacy"); err != nil {
		t.Fatal(err)
	}
	p.query = func(ctx context.Context, number string) (*wechatpay.TransferBillResponse, error) {
		queries.Add(1)
		if _, ok := ctx.Deadline(); !ok || number != original.OrderNo {
			t.Error("unbounded or wrong query")
		}
		return queriedWithdrawal(original, "SUCCESS"), nil
	}
	p.tick(context.Background())
	if queries.Load() != 0 {
		t.Fatal("no delay for pending lookup")
	}
	f.exec(t, "UPDATE withdrawal_transfers SET next_check_at=NOW()")
	done := make(chan struct{}, 8)
	for i := 0; i < 8; i++ {
		go func() { p.tick(context.Background()); done <- struct{}{} }()
	}
	for i := 0; i < 8; i++ {
		<-done
	}
	if creates.Load() != 1 || queries.Load() != 1 {
		t.Fatalf("creates=%d queries=%d", creates.Load(), queries.Load())
	}
	f.check(t, "SELECT status FROM user_orders WHERE order_no='WDLEGACY'", "pending")
	f.check(t, "SELECT COUNT(*) FROM user_orders WHERE status='success' AND amount_fen=100 AND amount=-10", "1")
	f.check(t, "SELECT COUNT(*) FROM withdrawal_transfers WHERE next_check_at IS NULL AND provider_state='SUCCESS' AND check_count=1 AND openid='fixture' AND app_id='app'", "1")
	f.check(t, "SELECT stones FROM users WHERE id=1", "99990")
	f.check(t, "SELECT COUNT(*) FROM stone_records", "1")
	data := certResult(t, f.certGet(withdrawalPath+"/status?request_id=withdraw-request01", ""), 200)
	if data["state"] != "SUCCESS" {
		t.Fatalf("incorrect status %v", data)
	}
}

func TestWithdrawalUncertainReconciliationMySQL(t *testing.T) {
	f, _, p := withdrawalRoutes(t)
	w := testWithdrawal("WDUNCERTAIN", 100)
	if _, err := p.cert.ReserveWithdrawal(w, 10, 100, p.wallet, p.records, p.orders); err != nil {
		t.Fatal(err)
	}
	w.BillNo = "bill" + w.OrderNo
	w.State = "WAIT_USER_CONFIRM"
	if err := p.cert.ApplyWithdrawalReceipt(w, p.wallet, p.records); err != nil {
		t.Fatal(err)
	}
	for _, alter := range []func(*wechatpay.TransferBillResponse){
		func(r *wechatpay.TransferBillResponse) { r.MerchantID = "other" }, func(r *wechatpay.TransferBillResponse) { r.AppID = "other" },
		func(r *wechatpay.TransferBillResponse) { r.OpenID = "" }, func(r *wechatpay.TransferBillResponse) { r.OpenID = "other" },
		func(r *wechatpay.TransferBillResponse) { r.OutBillNo = "other" }, func(r *wechatpay.TransferBillResponse) { r.AmountFen++ },
		func(r *wechatpay.TransferBillResponse) { r.TransferBillNo = "other" }, func(r *wechatpay.TransferBillResponse) { r.TransferBillNo = "" },
		func(r *wechatpay.TransferBillResponse) { r.State = "unknown" }, nil,
	} {
		p.query = func(context.Context, string) (*wechatpay.TransferBillResponse, error) {
			if alter == nil {
				return nil, context.DeadlineExceeded
			}
			r := queriedWithdrawal(w, "FAIL")
			alter(r)
			return r, nil
		}
		f.exec(t, "UPDATE withdrawal_transfers SET next_check_at=NOW()")
		p.tick(context.Background())
		f.check(t, "SELECT provider_state FROM withdrawal_transfers", "REVIEW")
		f.check(t, "SELECT status FROM user_orders", "pending")
		f.check(t, "SELECT stones FROM users WHERE id=1", "99990")
	}
	p.merchant = "other"
	p.query = func(context.Context, string) (*wechatpay.TransferBillResponse, error) {
		t.Fatal("sent bill to another merchant")
		return nil, nil
	}
	f.exec(t, "UPDATE withdrawal_transfers SET next_check_at=NOW()")
	p.tick(context.Background())
	p.merchant = "merchant"
	for _, state := range []string{"PROCESSING", "WAIT_USER_CONFIRM", "TRANSFERING", "CANCELING", "CANCELLED"} {
		p.query = func(context.Context, string) (*wechatpay.TransferBillResponse, error) {
			return queriedWithdrawal(w, state), nil
		}
		f.exec(t, "UPDATE withdrawal_transfers SET next_check_at=NOW()")
		p.tick(context.Background())
		f.check(t, "SELECT provider_state FROM withdrawal_transfers", state)
		if state != "CANCELLED" {
			f.check(t, "SELECT stones FROM users WHERE id=1", "99990")
		}
	}
	f.check(t, "SELECT stones FROM users WHERE id=1", "100000")
	f.check(t, "SELECT status FROM user_orders", "failed")
	f.check(t, "SELECT COUNT(*) FROM stone_records", "2")
}

func TestWithdrawalWorkerRecoveryMySQL(t *testing.T) {
	f, _, p := withdrawalRoutes(t)
	for _, no := range []string{"WD01", "WD02"} {
		if _, err := p.cert.ReserveWithdrawal(testWithdrawal(no, 100), 10, 100, p.wallet, p.records, p.orders); err != nil {
			t.Fatal(err)
		}
	}
	f.exec(t, "UPDATE withdrawal_transfers SET next_check_at=NOW()")
	// Simulate a crashed claimant and verify bounded lease/fair progress.
	first, err := f.orders.ClaimDueWithdrawal(context.Background())
	if err != nil || first == nil || first.OrderNo != "WD01" {
		t.Fatalf("claim %v %v", first, err)
	}
	p.query = func(ctx context.Context, no string) (*wechatpay.TransferBillResponse, error) {
		if no == "WD01" {
			return nil, context.DeadlineExceeded
		}
		return queriedWithdrawal(testWithdrawal(no, 100), "FAIL"), nil
	}
	p.tick(context.Background())
	f.check(t, "SELECT status FROM user_orders WHERE order_no='WD02'", "failed")
	f.check(t, "SELECT stones FROM users WHERE id=1", "99990")
	f.exec(t, "UPDATE withdrawal_transfers SET next_check_at=NOW() WHERE order_no='WD01'")
	p.tick(context.Background())
	f.check(t, "SELECT provider_state FROM withdrawal_transfers WHERE order_no='WD01'", "REVIEW")
	f.check(t, "SELECT stones FROM users WHERE id=1", "99990")
	ctx, cancel := context.WithCancel(context.Background())
	stop := p.start(ctx)
	cancel()
	done := make(chan struct{})
	go func() { stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker shutdown blocked")
	}
}

// A request may outlive token validation. The account may have been blocked or
// merged while the client was confirming; no new debit is then permitted.
func TestWithdrawalAccountAndReadinessMySQL(t *testing.T) {
	for _, tc := range []struct {
		kind, change string
		code         int
	}{
		{"client_unavailable", "", 503}, {"missing_sender", "", 503},
		{"blocked", "status='banned'", 403}, {"merged", "merge_status='merged_source',merged_to_user_id=2", 403},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			f, cfg, p := withdrawalRoutes(t)
			path := withdrawalPath
			if tc.kind == "client_unavailable" {
				p = newWithdrawalProcessor(cfg, f.cert, f.orders, p.wallet, p.records)
				if p.create != nil {
					t.Fatal("never contact a real payment provider in this fixture")
				}
				registerWithdrawalRoute(f.router.Group("/unready", func(c *gin.Context) { c.Set("code_session", &model.CodeSession{UserID: 1}) }), cfg, f.users, p)
				path = "/unready/wechatpay/withdraw"
			} else if tc.kind == "missing_sender" {
				p.create = nil
			} else {
				f.exec(t, "UPDATE users SET "+tc.change+" WHERE id=1")
				p.create = func(context.Context, model.WithdrawalTransfer) (*wechatpay.TransferBillResponse, error) {
					t.Error("unavailable account reached the provider")
					return nil, errors.New("blocked")
				}
			}
			// Record the balance even if a missing provider would have panicked.
			defer func() {
				if recover() != nil {
					t.Error("withdrawal panicked")
				}
				f.check(t, "SELECT stones FROM users WHERE id=1", "100000")
				f.check(t, "SELECT COUNT(*) FROM stone_records", "0")
				f.check(t, "SELECT COUNT(*) FROM user_orders WHERE type='withdraw'", "0")
				f.check(t, "SELECT COUNT(*) FROM withdrawal_transfers", "0")
			}()
			if w := f.post(path, withdrawBody); w.Code != tc.code {
				t.Errorf("got %d, want %d", w.Code, tc.code)
			}
		})
	}
}

func TestWithdrawalConfirmationRecoveryMySQL(t *testing.T) {
	f, cfg, p := withdrawalRoutes(t)
	var sent model.WithdrawalTransfer
	calls := 0
	p.create = func(_ context.Context, w model.WithdrawalTransfer) (*wechatpay.TransferBillResponse, error) {
		sent = w
		calls++
		r := queriedWithdrawal(w, "WAIT_USER_CONFIRM")
		pkg := "test-confirmation"
		r.PackageInfo = &pkg
		return r, nil
	}
	expect := func(data map[string]any, state string, permitted bool) {
		t.Helper()
		if data["state"] != state || data["transfer_bill_no"] != "bill"+sent.OrderNo || data["order_no"] != sent.OrderNo || data["request_id"] != sent.RequestID || data["amount_fen"] != float64(100) || data["expected_stones"] != float64(10) {
			t.Fatal("incorrect transfer identity")
		}
		for key, want := range map[string]string{"mch_id": "merchant", "app_id": "app", "package_info": "test-confirmation"} {
			v, ok := data[key]
			if ok != permitted || permitted && v != want {
				t.Errorf("wrong confirmation field %s, permitted=%v", key, permitted)
			}
		}
		if _, ok := data["openid"]; ok {
			t.Fatal("recipient leaked")
		}
	}
	const statusPath = withdrawalPath + "/status?request_id=withdraw-request01"
	read := func() map[string]any { return certResult(t, f.certGet(statusPath, ""), 200) }
	expect(certResult(t, f.post(withdrawalPath, withdrawBody), 200), "WAIT_USER_CONFIRM", true)
	expect(read(), "WAIT_USER_CONFIRM", true)
	p.query = func(context.Context, string) (*wechatpay.TransferBillResponse, error) {
		return queriedWithdrawal(sent, "WAIT_USER_CONFIRM"), nil
	}
	if err := p.reconcile(context.Background(), sent); err != nil {
		t.Fatal(err)
	}
	expect(certResult(t, f.post(withdrawalPath, withdrawBody), 200), "WAIT_USER_CONFIRM", true)
	certResult(t, f.certGet("/other/wechatpay/withdraw/status?request_id=withdraw-request01", ""), 404)
	for _, patch := range []string{"openid='Fixture'", "status='banned'", "merge_status='merged_source'", "merged_to_user_id=2"} {
		f.exec(t, "UPDATE users SET "+patch+" WHERE id=1")
		expect(read(), "WAIT_USER_CONFIRM", false)
		f.exec(t, "UPDATE users SET openid='fixture',status='active',merge_status='normal',merged_to_user_id=NULL WHERE id=1")
	}
	cfg.Wechat.AppID = "other"
	expect(read(), "WAIT_USER_CONFIRM", false)
	cfg.Wechat.AppID = "app"
	p.merchant = "other"
	expect(read(), "WAIT_USER_CONFIRM", false)
	p.merchant = "merchant"
	cfg.VirtualPay.Enabled = true
	expect(read(), "WAIT_USER_CONFIRM", false)
	cfg.VirtualPay.Enabled = false
	expect(read(), "WAIT_USER_CONFIRM", true)
	sent.State, sent.BillNo = "SUCCESS", "bill"+sent.OrderNo
	changed := sent
	changed.Stones++
	if err := p.cert.ApplyWithdrawalReceipt(changed, p.wallet, p.records); err == nil {
		t.Error("released changed units")
	}
	if err := p.cert.ApplyWithdrawalReceipt(sent, p.wallet, p.records); err != nil {
		t.Fatal(err)
	}
	expect(read(), "SUCCESS", false)
	f.check(t, "SELECT confirmation_package IS NULL FROM withdrawal_transfers", "1")
	f.check(t, "SELECT stones FROM users WHERE id=1", "99990")
	if calls != 1 {
		t.Fatal("resent transfer")
	}
}
