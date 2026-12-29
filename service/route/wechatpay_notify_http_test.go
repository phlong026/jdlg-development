package route

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/wechatpay-apiv3/wechatpay-go/services/payments"
	"service/config"
	"service/internal/testmysql"
	"service/model"
)

func TestWechatNotifyUnavailableNeverAcknowledgesDelivery(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		cfg := &config.Config{}
		cfg.WechatPay.Enabled = enabled
		cfg.WechatPay.MchID = "unregistered-test-merchant"
		cfg.WechatPay.APIv3Key = strings.Repeat("z", 32)
		router := gin.New()
		RegisterWechatPayRoutes(router.Group("/mini"), router.Group("/api/v1"), cfg, nil, nil, nil, nil, nil, nil, nil)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, httptest.NewRequest(http.MethodPost, "/api/v1/wechatpay/notify", strings.NewReader("{}")))
		if out.Code != http.StatusServiceUnavailable {
			t.Errorf("enabled=%v HTTP %d, want 503", enabled, out.Code)
		}
	}
}

func TestVerifiedWechatPaymentAcknowledgesOnlyCommittedRecharge(t *testing.T) {
	db := testmysql.Open(t, "JDLG_PAYMENT_TEST_MYSQL_DSN")
	setupPaymentRouteTables(t, db)
	if _, err := db.Exec("ALTER TABLE user_orders ALTER pay_channel SET DEFAULT 'wechatpay'"); err != nil {
		t.Fatal(err)
	}
	orders := model.NewUserOrderModel(db)
	const orderNo = "http-recharge-retry"
	err := orders.CreateDetailed(&model.UserOrder{UserID: 41, OrderNo: orderNo, Type: "recharge", OrderCategory: "recharge", Amount: 100, AmountFen: 1000, Status: "pending", ReviewStatus: "not_applicable"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.WechatPay.MchID = "fixture-merchant"
	cfg.Wechat.AppID = "fixture-app"
	number, paid, state := orderNo, int64(1000), "SUCCESS"
	notice := &payments.Transaction{Appid: &cfg.Wechat.AppID, Mchid: &cfg.WechatPay.MchID, OutTradeNo: &number, TradeState: &state, Amount: &payments.TransactionAmount{Total: &paid}}
	router := gin.New()
	router.POST("/fixture", func(c *gin.Context) { handleVerifiedWechatPayment(c, cfg, notice, orders, nil) })
	send := func(want int) {
		t.Helper()
		out := httptest.NewRecorder()
		router.ServeHTTP(out, httptest.NewRequest(http.MethodPost, "/fixture", nil))
		if out.Code != want {
			t.Fatalf("verified callback HTTP %d, want %d: %s", out.Code, want, out.Body.String())
		}
	}
	other := "different-merchant"
	notice.Mchid = &other
	send(http.StatusBadRequest)
	notice.Mchid = &cfg.WechatPay.MchID
	if _, err := db.Exec("CREATE TRIGGER interrupt_payment BEFORE INSERT ON stone_records FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test interrupted ledger'"); err != nil {
		t.Fatal(err)
	}
	send(http.StatusInternalServerError)
	if _, err := db.Exec("DROP TRIGGER interrupt_payment"); err != nil {
		t.Fatal(err)
	}
	send(http.StatusOK)
	send(http.StatusOK)
	var balance, rows int
	if err := db.QueryRow("SELECT stones, (SELECT COUNT(*) FROM stone_records WHERE remark=?) FROM users WHERE id=41", orderNo).Scan(&balance, &rows); err != nil {
		t.Fatal(err)
	}
	if balance != 110 || rows != 1 {
		t.Fatalf("after callback replay: balance=%d ledger rows=%d", balance, rows)
	}
}
