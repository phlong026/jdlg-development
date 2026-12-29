package route

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"service/component/wechatpay"
	"service/config"
	"service/model"
)

type withdrawalProcessor struct {
	cert     *model.CertificationApplicationModel
	orders   *model.UserOrderModel
	wallet   *model.UserRedisModel
	records  *model.StoneRecordModel
	merchant string
	create   func(context.Context, model.WithdrawalTransfer) (*wechatpay.TransferBillResponse, error)
	query    func(context.Context, string) (*wechatpay.TransferBillResponse, error)
}

func newWithdrawalProcessor(cfg *config.Config, cert *model.CertificationApplicationModel, orders *model.UserOrderModel, wallet *model.UserRedisModel, records *model.StoneRecordModel) *withdrawalProcessor {
	p := &withdrawalProcessor{cert: cert, orders: orders, wallet: wallet, records: records}
	if cfg == nil || !cfg.WechatPay.Enabled || wechatpay.Client() == nil {
		return p
	}
	p.merchant = cfg.WechatPay.MchID
	p.query = wechatpay.QueryTransferBill
	p.create = func(ctx context.Context, w model.WithdrawalTransfer) (*wechatpay.TransferBillResponse, error) {
		notifyURL := cfg.WechatPay.TransferNotifyURL
		// A transfer callback is distinct from a JSAPI purchase notification.
		// Without a dedicated URL the compensator still queries the exact bill.
		a1, a2, b1, b2 := "活动名称", "余额提现", "奖励说明", "设计师/企业认证用户提现"
		reportInfos := []wechatpay.TransferSceneReportInfo{
			{InfoType: &a1, InfoContent: &a2},
			{InfoType: &b1, InfoContent: &b2},
		}

		return wechatpay.CreateTransferBill(ctx, w.AppID, w.OrderNo, w.SceneID, w.OpenID, w.AmountFen, w.Description(), notifyURL, reportInfos)
	}
	return p
}

func registerWithdrawalRoute(miniprogramAuth *gin.RouterGroup, cfg *config.Config, userDBModel *model.UserModel, payments *withdrawalProcessor) {
	miniprogramAuth.GET("/wechatpay/withdraw/status", func(c *gin.Context) {
		session := GetTokenCodeSession(c)
		if session == nil {
			c.JSON(401, gin.H{"code": 401, "msg": "未通过token验证"})
			return
		}
		if payments.orders == nil || payments.orders.DB == nil {
			c.JSON(503, gin.H{"code": 503, "msg": "提现查询暂不可用"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		w, err := payments.orders.WithdrawalByRequest(ctx, session.UserID, c.Query("request_id"))
		if errors.Is(err, sql.ErrNoRows) {
			c.JSON(404, gin.H{"code": 404, "msg": "未找到提现申请，请保留原请求号"})
			return
		}
		if errors.Is(err, model.ErrWithdrawalConsent) {
			c.JSON(400, gin.H{"code": 400, "msg": "请求号无效"})
			return
		}
		if err != nil {
			c.JSON(500, gin.H{"code": 500, "msg": "暂时无法查询提现状态"})
			return
		}
		payments.writeResponse(c, cfg, w)
	})
	// 发起提现（商家转账用户确认模式）：仅已认证设计师/企业可提现，扣灵石并调微信转账接口
	miniprogramAuth.POST("/wechatpay/withdraw", func(c *gin.Context) {
		codeSession := GetTokenCodeSession(c)
		if codeSession == nil {
			c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未通过token验证"})
			return
		}
		// 阶段 4.3（D3 决策）：虚拟支付启用后，提现功能一期暂停。
		// 等阶段 0.6 资金路径调研完成、二级商户号→对公账户提现链路理顺后再恢复。
		if cfg.VirtualPay.Enabled {
			c.JSON(http.StatusForbidden, gin.H{"code": 403, "msg": "提现功能维护中，恢复时间将另行通知"})
			return
		}
		if !cfg.WechatPay.Enabled || !cfg.WechatPay.WithdrawEnabled {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "提现功能未开放或微信支付未配置"})
			return
		}
		user, err := userDBModel.GetByID(codeSession.UserID)
		if err != nil || user == nil {
			c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "用户不存在"})
			return
		}
		currentCanWithdraw, err := payments.cert.SyncUserCanWithdraw(userDBModel, codeSession.UserID)
		if err != nil {
			log.Printf("[WechatPay] operation=withdraw_eligibility error_type=%T", err)
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "暂时无法确认提现资格，请稍后重试"})
			return
		}
		user.CanWithdraw = currentCanWithdraw

		var req struct {
			AmountFen      int64  `json:"amount_fen" binding:"required,min=1"`
			ExpectedStones int64  `json:"expected_stones"`
			RequestID      string `json:"request_id"`
		}
		bindErr := bindPaymentJSON(c, &req)
		// Preserve eligibility errors for an unauthorized first withdrawal.
		// A valid prior request may still be queried after a refund.
		if !user.CanWithdraw && (bindErr != nil || req.RequestID == "") {
			c.JSON(http.StatusForbidden, gin.H{"code": 403, "msg": "仅已认证的设计师或企业可提现"})
			return
		}
		if bindErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "提现参数错误，请刷新或升级小程序后重新确认"})
			return
		}
		transfer := model.WithdrawalTransfer{UserID: codeSession.UserID, OpenID: user.OpenID, MerchantID: payments.merchant, AppID: cfg.Wechat.AppID, SceneID: cfg.WechatPay.TransferSceneId, OrderNo: model.GenerateOrderNo("WD"), AmountFen: req.AmountFen, Stones: req.ExpectedStones, RequestID: req.RequestID}
		// Check the original request before rejecting a new reservation. An
		// unavailable sender must never consume the user's balance.
		if payments.create == nil || payments.merchant != cfg.WechatPay.MchID {
			transfer.MerchantID = ""
		}
		replay, err := payments.cert.ReserveWithdrawal(transfer, cfg.WechatPay.WithdrawStoneToFen, cfg.WechatPay.WithdrawMinFen, payments.wallet, payments.records, payments.orders)
		if err != nil {
			var conflict model.CertificationConflict
			switch {
			case errors.As(err, &conflict):
				c.JSON(403, gin.H{"code": 403, "msg": conflict.Error()})
			case errors.Is(err, model.ErrWithdrawalUnavailable):
				c.JSON(503, gin.H{"code": 503, "msg": err.Error()})
			case errors.Is(err, model.ErrWithdrawalConsent), errors.Is(err, model.ErrWithdrawalRequestConflict), errors.Is(err, model.ErrWithdrawalReview):
				data := gin.H{"state": "REVIEW"}
				if errors.Is(err, model.ErrWithdrawalConsent) {
					data["reason"] = "consent_required"
				}
				if errors.Is(err, model.ErrWithdrawalRequestConflict) {
					data["reason"] = "request_conflict"
				}
				c.JSON(409, gin.H{"code": 409, "msg": err.Error(), "data": data})
			case errors.Is(err, model.ErrWithdrawalAmount), errors.Is(err, model.ErrWithdrawalLimit), errors.Is(err, model.ErrInsufficientStones):
				c.JSON(400, gin.H{"code": 400, "msg": err.Error()})
			default:
				log.Printf("[WechatPay] operation=reserve_withdrawal error_type=%T", err)
				c.JSON(500, gin.H{"code": 500, "msg": "创建提现订单失败"})
			}
			return
		}
		if replay != nil {
			payments.writeResponse(c, cfg, *replay)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		resp, err := payments.create(ctx, transfer)
		if ctx.Err() == nil && withdrawalOutcome(transfer.OrderNo, resp, err) != "review" && matchesTransfer(transfer, resp, false) {
			transfer.State, transfer.BillNo = resp.State, resp.TransferBillNo
			if resp.State == "WAIT_USER_CONFIRM" && resp.PackageInfo != nil {
				transfer.ConfirmationPackage = *resp.PackageInfo
			}
			err = payments.cert.ApplyWithdrawalReceipt(transfer, payments.wallet, payments.records)
			if err == nil {
				payments.writeResponse(c, cfg, transfer)
				return
			}
		}
		payments.hold(transfer.OrderNo, err)
		transfer.State = "REVIEW"
		payments.writeResponse(c, cfg, transfer)
	})
}

func (p *withdrawalProcessor) writeResponse(c *gin.Context, cfg *config.Config, w model.WithdrawalTransfer) {
	c.Header("Cache-Control", "no-store")
	data := gin.H{"order_no": w.OrderNo, "state": w.State, "request_id": w.RequestID, "amount_fen": w.AmountFen, "expected_stones": w.Stones, "transfer_bill_no": w.BillNo}
	switch w.State {
	case "SUCCESS", "WAIT_USER_CONFIRM", "ACCEPTED", "PROCESSING", "TRANSFERING":
		if w.State == "WAIT_USER_CONFIRM" && cfg.WechatPay.Enabled && cfg.WechatPay.WithdrawEnabled && !cfg.VirtualPay.Enabled &&
			p.merchant != "" && p.merchant == cfg.WechatPay.MchID && w.MerchantID == p.merchant && w.AppID == cfg.Wechat.AppID {
			ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
			defer cancel()
			pkg, err := p.orders.WithdrawalConfirmation(ctx, w)
			if err != nil {
				log.Printf("[WechatPay] operation=withdrawal_confirmation order_no=%s error_type=%T", w.OrderNo, err)
				c.JSON(503, gin.H{"code": 503, "msg": "暂时无法读取确认信息，请稍后查询原单", "data": data})
				return
			}
			if pkg != "" {
				data["package_info"], data["mch_id"], data["app_id"] = pkg, w.MerchantID, w.AppID
			}
		}
		c.JSON(200, gin.H{"code": 0, "msg": "ok", "data": data})
	case "FAIL", "CANCELLED":
		c.JSON(502, gin.H{"code": 502, "msg": "转账失败，灵石已退回", "data": data})
	default:
		data["state"] = "REVIEW"
		c.JSON(409, gin.H{"code": 409, "msg": "转账结果待核对，请勿重复发起，请凭订单号联系客服", "data": data})
	}
}

func (p *withdrawalProcessor) hold(number string, cause error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := p.orders.MarkWithdrawalReview(ctx, number)
	log.Printf("[WechatPay] operation=withdrawal_review order_no=%s error_type=%T store_error_type=%T", number, cause, err)
}

func withdrawalOutcome(number string, resp *wechatpay.TransferBillResponse, err error) string {
	if err != nil || resp == nil || number == "" || resp.OutBillNo != number || resp.TransferBillNo == "" {
		return "review"
	}
	switch resp.State {
	case "FAIL", "CANCELLED":
		return "failed"
	case "WAIT_USER_CONFIRM":
		if resp.PackageInfo == nil || *resp.PackageInfo == "" {
			return "review"
		}
		return "accepted"
	case "ACCEPTED", "PROCESSING", "TRANSFERING", "SUCCESS":
		return "accepted"
	default:
		return "review"
	}
}

// Only GETs run in this worker. Its input consists exclusively of new,
// reserved bills with a frozen recipient and merchant. It never initiates
// a transfer, even after a crash between committing and sending a request.
func (p *withdrawalProcessor) start(parent context.Context) func() {
	if p.query == nil || p.merchant == "" || p.orders == nil || p.orders.DB == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				p.tick(ctx)
			}
		}
	}()
	return func() { cancel(); <-stopped }
}

func (p *withdrawalProcessor) tick(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	for n := 0; n < 25 && ctx.Err() == nil; n++ {
		w, err := p.orders.ClaimDueWithdrawal(ctx)
		if err != nil {
			log.Printf("[WechatPay] operation=withdrawal_claim error_type=%T", err)
			return
		}
		if w == nil {
			return
		}
		if err := p.reconcile(ctx, *w); err != nil {
			if parent.Err() != nil {
				return
			}
			p.hold(w.OrderNo, err)
		}
	}
}

func (p *withdrawalProcessor) reconcile(parent context.Context, w model.WithdrawalTransfer) error {
	if w.MerchantID != p.merchant || w.MerchantID == "" || p.query == nil {
		return model.ErrWithdrawalReview
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	response, err := p.query(ctx, w.OrderNo)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !matchesTransfer(w, response, true) {
		return model.ErrWithdrawalReview
	}
	w.State, w.BillNo = response.State, response.TransferBillNo
	return p.cert.ApplyWithdrawalReceipt(w, p.wallet, p.records)
}

// The create response only guarantees the two bill numbers. The signed
// query must also reproduce the original app, merchant, amount and recipient.
func matchesTransfer(w model.WithdrawalTransfer, r *wechatpay.TransferBillResponse, query bool) bool {
	if r == nil || r.OutBillNo != w.OrderNo || r.TransferBillNo == "" || w.BillNo != "" && w.BillNo != r.TransferBillNo {
		return false
	}
	return ((!query && r.AppID == "") || r.AppID == w.AppID) &&
		((!query && r.MerchantID == "") || r.MerchantID == w.MerchantID) &&
		((!query && r.OpenID == "") || r.OpenID == w.OpenID) &&
		((!query && r.AmountFen == 0) || r.AmountFen == w.AmountFen)
}
