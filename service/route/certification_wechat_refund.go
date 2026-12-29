package route

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/wechatpay-apiv3/wechatpay-go/core/auth/verifiers"
	"github.com/wechatpay-apiv3/wechatpay-go/core/downloader"
	"github.com/wechatpay-apiv3/wechatpay-go/core/notify"
	"github.com/wechatpay-apiv3/wechatpay-go/services/payments"
	"github.com/wechatpay-apiv3/wechatpay-go/services/payments/jsapi"
	"github.com/wechatpay-apiv3/wechatpay-go/services/refunddomestic"

	"service/component/wechatpay"
	"service/config"
	"service/model"
)

// A notification and an operator lookup are both evidence, never a refund
// instruction. Only the SDK's verified results reach the account transaction.
type wechatCertificationRefund struct {
	Merchant    string                 `json:"mchid"`
	Transaction string                 `json:"transaction_id"`
	Order       string                 `json:"out_trade_no"`
	Provider    string                 `json:"refund_id"`
	Reference   string                 `json:"out_refund_no"`
	Status      string                 `json:"refund_status"`
	Amount      *refunddomestic.Amount `json:"amount"`
}

func readCertificationRefund(ctx context.Context, handler *notify.Handler, req *http.Request) (*wechatCertificationRefund, error) {
	r := new(wechatCertificationRefund)
	event, err := handler.ParseNotifyRequest(ctx, req, r)
	if err != nil || event == nil || event.ID == "" || event.EventType != "REFUND.SUCCESS" || event.Resource == nil || event.Resource.OriginalType != "refund" {
		return nil, model.ErrCertificationPaymentMismatch
	}
	return r, nil
}

func queryWechatCertificationPayment(ctx context.Context, merchant, number string) (*payments.Transaction, error) {
	client := wechatpay.Client()
	if client == nil {
		return nil, model.ErrCertificationReceiptRequired
	}
	api := jsapi.JsapiApiService{Client: client}
	tx, _, err := api.QueryOrderByOutTradeNo(ctx, jsapi.QueryOrderByOutTradeNoRequest{Mchid: &merchant, OutTradeNo: &number})
	return tx, err
}

func sameWechatField(s *string, want string) bool { return s != nil && want != "" && *s == want }

func applyWechatCertificationRefund(ctx context.Context, cfg *config.Config, orders *model.UserOrderModel, cert *model.CertificationApplicationModel, r *wechatCertificationRefund, query func(context.Context, string, string) (*payments.Transaction, error)) error {
	if orders == nil || cert == nil || orders.DB == nil || orders.DB != cert.DB || query == nil {
		return model.ErrCertificationReceiptRequired
	}
	if r == nil || r.Merchant == "" || r.Merchant != cfg.WechatPay.MchID || r.Status != "SUCCESS" || r.Order == "" || r.Transaction == "" || r.Reference == "" || r.Provider == "" ||
		len(r.Order) > 32 || len(r.Reference) > 64 || len(r.Provider) > 32 || r.Amount == nil || r.Amount.Total == nil || r.Amount.Refund == nil ||
		*r.Amount.Total <= 0 || *r.Amount.Total != *r.Amount.Refund || r.Amount.PayerTotal == nil || r.Amount.PayerRefund == nil ||
		*r.Amount.PayerTotal < 0 || *r.Amount.PayerTotal > *r.Amount.Total || *r.Amount.PayerTotal != *r.Amount.PayerRefund ||
		(r.Amount.Currency != nil && *r.Amount.Currency != "CNY") {
		return model.ErrCertificationPaymentMismatch
	}
	o, err := orders.GetByOrderNo(r.Order)
	if err != nil {
		return err
	}
	if o.Type != "certification" || o.PayChannel != "wechatpay" || o.OrderNo != r.Order || parseCertificationApplicationID(o.Description) <= 0 {
		return model.ErrCertificationPaymentMismatch
	}
	tx, err := query(ctx, r.Merchant, r.Order)
	if err != nil || ctx.Err() != nil {
		return model.ErrCertificationReceiptRequired
	}
	if tx == nil || !sameWechatField(tx.Appid, cfg.Wechat.AppID) || !sameWechatField(tx.Mchid, r.Merchant) || !sameWechatField(tx.OutTradeNo, r.Order) ||
		!sameWechatField(tx.TradeState, "REFUND") || !sameWechatField(tx.TransactionId, r.Transaction) || !sameWechatField(tx.TradeType, "JSAPI") ||
		tx.Amount == nil || !sameWechatField(tx.Amount.Currency, "CNY") || tx.Amount.Total == nil || *tx.Amount.Total != *r.Amount.Total ||
		tx.Amount.PayerTotal == nil || *tx.Amount.PayerTotal != *r.Amount.PayerTotal || tx.Payer == nil || tx.Payer.Openid == nil || *tx.Payer.Openid == "" {
		return model.ErrCertificationPaymentMismatch
	}
	return cert.CompleteWechatRefund(o, parseCertificationApplicationID(o.Description), *r.Amount.Total, *r.Amount.PayerRefund, *tx.Payer.Openid, r.Reference, r.Provider)
}

func registerCertificationWechatRefund(v1 *gin.RouterGroup, cfg *config.Config, orders *model.UserOrderModel, cert *model.CertificationApplicationModel) {
	v1.POST("/wechatpay/certification-refund-notify", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Second)
		defer cancel()
		visitor := downloader.MgrInstance().GetCertificateVisitor(cfg.WechatPay.MchID)
		if !cfg.WechatPay.Enabled || visitor == nil || visitor.GetNewestSerial(ctx) == "" {
			c.JSON(503, gin.H{"code": "FAIL", "message": "微信支付服务未就绪"})
			return
		}
		handler, err := notify.NewRSANotifyHandler(cfg.WechatPay.APIv3Key, verifiers.NewSHA256WithRSAVerifier(visitor))
		if err != nil {
			c.JSON(503, gin.H{"code": "FAIL", "message": "微信支付验签未就绪"})
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		receipt, err := readCertificationRefund(ctx, handler, c.Request)
		if err != nil {
			c.JSON(401, gin.H{"code": "FAIL", "message": "退款通知未通过核验"})
			return
		}
		if err := applyWechatCertificationRefund(ctx, cfg, orders, cert, receipt, queryWechatCertificationPayment); err != nil {
			c.JSON(500, gin.H{"code": "FAIL", "message": "认证退款待核对"})
			return
		}
		c.Status(http.StatusNoContent)
	})
}

func verifiedLookupRefund(merchant, number, ref string, r *refunddomestic.Refund) (*wechatCertificationRefund, error) {
	if r == nil || r.Status == nil || string(*r.Status) != "SUCCESS" || !sameWechatField(r.OutRefundNo, ref) || !sameWechatField(r.OutTradeNo, number) ||
		r.RefundId == nil || r.TransactionId == nil || r.Amount == nil || !sameWechatField(r.Amount.Currency, "CNY") {
		return nil, model.ErrCertificationPaymentMismatch
	}
	return &wechatCertificationRefund{Merchant: merchant, Transaction: *r.TransactionId, Order: number, Provider: *r.RefundId, Reference: ref, Status: string(*r.Status), Amount: r.Amount}, nil
}

// Missing notifications can be reconciled one at a time using the refund
// number from the merchant statement. An operator cannot assert success.
func registerCertificationWechatRefundLookup(admin *gin.RouterGroup, cfg *config.Config, orders *model.UserOrderModel, cert *model.CertificationApplicationModel) {
	admin.POST("/certification-applications/:id/check-wechat-refund", func(c *gin.Context) {
		if !platformCertificationAdmin(c) {
			c.JSON(403, gin.H{"code": 403, "msg": "需要平台管理员权限"})
			return
		}
		var req struct {
			Number string `json:"order_no"`
			Ref    string `json:"out_refund_no"`
		}
		if !recoveryRequest(c, &req, "order_no", "out_refund_no") || len(req.Number) > 32 || req.Number == "" || len(req.Ref) > 64 || req.Ref == "" ||
			strings.IndexFunc(req.Ref, func(ch rune) bool {
				return !(ch >= '0' && ch <= '9' || ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || strings.ContainsRune("_-|*@", ch))
			}) >= 0 {
			c.JSON(400, gin.H{"code": 400, "msg": "请核对订单号与商户退款单号"})
			return
		}
		client := wechatpay.Client()
		if !cfg.WechatPay.Enabled || client == nil || orders == nil {
			c.JSON(503, gin.H{"code": 503, "msg": "微信支付服务未就绪"})
			return
		}
		order, err := orders.GetByOrderNo(req.Number)
		if err != nil || order.OrderNo != req.Number || order.Type != "certification" || order.PayChannel != "wechatpay" || order.Description != "certification:"+c.Param("id") {
			c.JSON(409, gin.H{"code": 409, "msg": "原认证订单不匹配"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		api := refunddomestic.RefundsApiService{Client: client}
		response, _, err := api.QueryByOutRefundNo(ctx, refunddomestic.QueryByOutRefundNoRequest{OutRefundNo: &req.Ref})
		if err != nil {
			c.JSON(503, gin.H{"code": 503, "msg": "渠道查单暂不可用，未确认退款"})
			return
		}
		receipt, err := verifiedLookupRefund(cfg.WechatPay.MchID, req.Number, req.Ref, response)
		if err == nil {
			err = applyWechatCertificationRefund(ctx, cfg, orders, cert, receipt, queryWechatCertificationPayment)
		}
		if errors.Is(err, model.ErrCertificationPaymentMismatch) || errors.Is(err, model.ErrCertificationReceiptRequired) {
			c.JSON(409, gin.H{"code": 409, "msg": "未核实整笔认证退款，请核对渠道原单"})
			return
		}
		certificationRecoveryResponse(c, err)
	})
}
