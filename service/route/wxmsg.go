package route

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"service/component/virtualpay"
	"service/config"
	"service/function"
	"service/model"
)

type xpayCoinInfo struct {
	Quantity    int64
	OrigPrice   *int64
	ActualPrice *int64
}

type xpayInnerFields struct {
	Env             *int
	CoinInfo        *xpayCoinInfo
	Event           string
	OutTradeNo      string
	OpenID          string
	RetCode         *int
	RetMsg          string
	MchOrderID      string
	MchRefundID     string
	WxOrderID       string
	Raw             []byte
	WxRefundID      string
	RefundFee       *int64
	OrderIDConflict bool
	RefundProcessed bool
	verifiedPush    bool // Set only after verifying and decrypting this delivery, never on admin replay.
	RefundReleased  bool
}

// extractInnerFields 用 map 解析推送明文，兼容大小写不一的字段命名。
func extractInnerFields(b []byte) (*xpayInnerFields, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	pick := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := raw[k]; ok {
				var s string
				if err := json.Unmarshal(v, &s); err == nil && s != "" {
					return s
				}
			}
		}
		return ""
	}
	pickInt := func(keys ...string) *int {
		for _, k := range keys {
			v, ok := raw[k]
			if !ok || string(v) == "null" {
				continue
			}
			var n int
			if err := json.Unmarshal(v, &n); err == nil {
				return &n
			}
			var s string
			if err := json.Unmarshal(v, &s); err == nil {
				parsed, err := strconv.Atoi(strings.TrimSpace(s))
				if err == nil {
					return &parsed
				}
			}
		}
		return nil
	}
	pickInt64 := func(keys ...string) *int64 {
		for _, k := range keys {
			v, ok := raw[k]
			if !ok || string(v) == "null" {
				continue
			}
			var n int64
			if err := json.Unmarshal(v, &n); err == nil {
				return &n
			}
			var s string
			if err := json.Unmarshal(v, &s); err == nil {
				parsed, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
				if err == nil {
					return &parsed
				}
			}
		}
		return nil
	}
	outTradeNo := pick("OutTradeNo", "out_trade_no", "outTradeNo")
	mchOrderID := pick("MchOrderId", "MchOrderID", "mch_order_id", "mchOrderId")
	fields := &xpayInnerFields{
		Event: pick("Event", "event"), OutTradeNo: outTradeNo, MchOrderID: mchOrderID,
		OpenID: pick("OpenId", "openid", "OpenID"), RetCode: pickInt("RetCode", "ret_code", "retCode"),
		RetMsg:      pick("RetMsg", "ret_msg", "retMsg"),
		MchRefundID: pick("MchRefundId", "MchRefundID", "mch_refund_id", "mchRefundId"),
		WxRefundID:  pick("WxRefundId", "WxRefundID", "wx_refund_id", "wxRefundId"),
		RefundFee:   pickInt64("RefundFee", "refund_fee", "refundFee"),
	}
	if fields.Event == "xpay_refund_notify" {
		fields.Raw = b
		fields.WxOrderID = pick("WxOrderId", "WxOrderID", "wx_order_id")
		fields.Env = pickInt("Env", "env")
		fields.OrderIDConflict = outTradeNo != "" && mchOrderID != "" && outTradeNo != mchOrderID
		if fields.OutTradeNo == "" {
			fields.OutTradeNo = mchOrderID
		}
	}
	if fields.Event == "xpay_coin_pay_notify" {
		var coin struct {
			Env      *int
			CoinInfo *xpayCoinInfo
		}
		if err := json.Unmarshal(b, &coin); err != nil {
			return nil, fmt.Errorf("invalid coin receipt: %w", err)
		}
		fields.Env, fields.CoinInfo = coin.Env, coin.CoinInfo
	}
	return fields, nil
}

// extractOuterFields 解析推送外层 JSON。
//
// 外层字段名各家文档约定不一（公众号/小程序 token 配置时大写、回调推送时混用），
// 用 map 取值统一兼容。
type xpayOuterFields struct {
	Encrypt   string
	Signature string
	Timestamp string
	Nonce     string
}

func extractOuterFields(b []byte) (*xpayOuterFields, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}
	pick := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := raw[k]; ok {
				var s string
				if err := json.Unmarshal(v, &s); err == nil && s != "" {
					return s
				}
			}
		}
		return ""
	}
	return &xpayOuterFields{
		Encrypt:   pick("Encrypt", "encrypt"),
		Signature: pick("MsgSignature", "Signature", "signature", "msg_signature"),
		Timestamp: pick("TimeStamp", "timestamp"),
		Nonce:     pick("Nonce", "nonce"),
	}, nil
}

func firstQueryValue(query url.Values, keys ...string) string {
	for _, key := range keys {
		if value := query.Get(key); value != "" {
			return value
		}
	}
	return ""
}

func extractOuterFieldsWithQuery(b []byte, query url.Values) (*xpayOuterFields, error) {
	outer, err := extractOuterFields(b)
	if err != nil {
		return nil, err
	}
	if outer.Signature == "" {
		outer.Signature = firstQueryValue(query, "msg_signature", "signature")
	}
	if outer.Timestamp == "" {
		outer.Timestamp = firstQueryValue(query, "timestamp")
	}
	if outer.Nonce == "" {
		outer.Nonce = firstQueryValue(query, "nonce")
	}
	return outer, nil
}

// RegisterWXMsgRoutes 注册 /api/v1/wxmsg/push 推送统一入口。
//
// 不需要 token 验证（来源是微信，验签靠 signature + AES 解密）。
//
// 已完成的业务返回成功回执。读取、认证或处理失败时返回错误，允许微信重试。
func RegisterWXMsgRoutes(v1 *gin.RouterGroup, cfg *config.Config, deps VirtualPayDeps) {
	// GET /wxmsg/push —— 微信消息推送 URL 验证（仅在 mp 后台「提交」配置时触发一次）。
	//
	// 微信发送 GET 请求，参数：signature / timestamp / nonce / echostr。
	// 验签算法：sha1(sort([token, timestamp, nonce]))，通过后原样返回 echostr 即完成验证。
	v1.GET("/wxmsg/push", func(c *gin.Context) {
		signature := c.Query("signature")
		timestamp := c.Query("timestamp")
		nonce := c.Query("nonce")
		echostr := c.Query("echostr")
		if signature == "" || timestamp == "" || nonce == "" || echostr == "" {
			c.String(http.StatusBadRequest, "missing params")
			return
		}
		// 复用 VerifyPushSignature：URL 验证时 encrypt 参数为空，排序拼接 [token, timestamp, nonce]
		arr := []string{cfg.VirtualPay.MessageToken, timestamp, nonce}
		sort.Strings(arr)
		h := sha1.New()
		for _, s := range arr {
			h.Write([]byte(s))
		}
		if hex.EncodeToString(h.Sum(nil)) != signature {
			log.Printf("[WXMsg] URL verify failed: signature mismatch")
			c.String(http.StatusForbidden, "signature mismatch")
			return
		}
		c.String(http.StatusOK, echostr)
	})

	v1.POST("/wxmsg/push", func(c *gin.Context) {
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
		if err != nil {
			log.Printf("[WXMsg] read body err: %v", err)
			c.JSON(http.StatusBadRequest, gin.H{"ErrCode": 1, "ErrMsg": "invalid request"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		defer cancel()
		event, outTradeNo, _, processErr := handleXPayPush(ctx, body, c.Request.URL.Query(), cfg, deps)
		if processErr != nil {
			if event == wechatAvatarReviewEvent {
				log.Printf("[WXMsg] avatar review unavailable error_type=%T", processErr)
			} else {
				log.Printf("[WXMsg] handle err: event=%s orderNo=%s err=%v", event, outTradeNo, processErr)
			}
			status := http.StatusServiceUnavailable
			if event == "" {
				status = http.StatusBadRequest
			}
			c.JSON(status, gin.H{"ErrCode": 1, "ErrMsg": "notification not processed"})
			return
		}
		if event == wechatAvatarReviewEvent && deps.ReceiveAvatarReview != nil {
			c.String(http.StatusOK, "success")
			return
		}
		c.JSON(http.StatusOK, gin.H{"ErrCode": 0, "ErrMsg": "ok"})
	})
}

// handleXPayPush 解析、验签、解密、幂等去重、业务分发。
//
// 抽成纯函数（不依赖 *gin.Context）便于阶段 3.1 单测覆盖。
//
// 返回 (event, outTradeNo, openID, err)：
//   - 任意校验失败时 err 非空，但 event/outTradeNo/openID 仍尽力填，便于日志定位
//   - 幂等命中（重复推送）返回 nil 错误，调用方按"已 ack"对待
func handleXPayPush(ctx context.Context, rawBody []byte, query url.Values, cfg *config.Config, deps VirtualPayDeps) (event, outTradeNo, openID string, err error) {
	canReconcile := deps.UserOrderModel != nil && deps.UserOrderModel.DB != nil &&
		deps.CertificationModel != nil && deps.CertificationModel.DB == deps.UserOrderModel.DB &&
		deps.XPayMessageLogModel != nil && deps.XPayMessageLogModel.DB == deps.UserOrderModel.DB &&
		strings.TrimSpace(cfg.VirtualPay.MessageToken) != "" && strings.TrimSpace(cfg.VirtualPay.MessageEncodingAESKey) != "" && strings.TrimSpace(cfg.Wechat.AppID) != ""
	if !cfg.VirtualPay.Enabled && !canReconcile && deps.ReceiveAvatarReview == nil {
		return "", "", "", errors.New("virtualpay not enabled")
	}

	var outer *xpayOuterFields
	outer, err = extractOuterFieldsWithQuery(rawBody, query)
	if err != nil {
		return "", "", "", err
	}
	if outer.Encrypt == "" || outer.Signature == "" || outer.Timestamp == "" || outer.Nonce == "" {
		return "", "", "", errors.New("missing required push fields")
	}

	// 1. 验签
	if !virtualpay.VerifyPushSignature(cfg.VirtualPay.MessageToken, outer.Timestamp, outer.Nonce, outer.Encrypt, outer.Signature) {
		return "", "", "", errors.New("signature verify failed")
	}

	// 2. 解密
	plain, err := virtualpay.DecryptPushMessage(cfg.VirtualPay.MessageEncodingAESKey, outer.Encrypt, cfg.Wechat.AppID)
	if err != nil {
		return "", "", "", err
	}

	// 3. 解析内层 JSON
	inner, err := extractInnerFields(plain)
	if err != nil {
		return "", "", "", err
	}
	inner.verifiedPush = true
	event = inner.Event
	outTradeNo = inner.OutTradeNo
	openID = inner.OpenID
	if event == "" {
		return "", outTradeNo, openID, errors.New("push missing Event")
	}

	// Media callbacks use the same AppID and signature, independent of whether
	// the Mini Program currently allows virtual payments.
	if event == wechatAvatarReviewEvent && deps.ReceiveAvatarReview != nil {
		mediaCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		return event, "", "", deps.ReceiveAvatarReview(mediaCtx, plain)
	}
	// A media-only listener has no evidence that a payment was settled.
	// Leave payment acknowledgements to the same checks as the full listener.
	// Turning off new sales must not discard a signed refund for a historical
	// certification. Keep every other payment event behind the original switch.
	if !cfg.VirtualPay.Enabled && (!canReconcile || event != "xpay_refund_notify") {
		return "", "", "", errors.New("virtualpay not enabled")
	}
	if event == "xpay_refund_notify" && (inner.OrderIDConflict || outTradeNo == "") {
		return event, outTradeNo, openID, errors.New("invalid refund order number")
	}
	if !cfg.VirtualPay.Enabled {
		order, err := deps.UserOrderModel.GetByOrderNo(outTradeNo)
		if err != nil {
			return event, outTradeNo, openID, err
		}
		if order.OrderNo != outTradeNo || order.Type != "certification" || order.PayChannel != "virtualpay" {
			return event, outTradeNo, openID, model.ErrCertificationPaymentMismatch
		}
	}

	// 持久保留已验签的代币通知，到账失败时客户端确认、定时任务均可重试。
	if event == "xpay_coin_pay_notify" && deps.XPayMessageLogModel != nil {
		if outTradeNo == "" {
			return event, outTradeNo, openID, errors.New("missing coin order number")
		}
		if err := deps.XPayMessageLogModel.SaveVerifiedCoinReceipt(outTradeNo, openID, string(plain)); err != nil {
			return event, outTradeNo, openID, fmt.Errorf("save verified coin payment: %w", err)
		}
	}
	// A verified refund receipt is evidence even when business settlement fails.
	// Persist it before reclaiming entitlements so replay always uses the exact
	// RetCode and refund IDs received from WeChat.
	if event == "xpay_refund_notify" && deps.XPayMessageLogModel != nil {
		if err := deps.XPayMessageLogModel.SaveVerifiedRefundReceipt(outTradeNo, openID, string(plain)); err != nil {
			return event, outTradeNo, openID, fmt.Errorf("save verified refund receipt: %w", err)
		}
	}
	if dispatchErr := dispatchXPayEvent(ctx, inner, cfg, deps); dispatchErr != nil {
		return event, outTradeNo, openID, dispatchErr
	}
	if event == "xpay_refund_notify" && inner.RefundProcessed && deps.XPayMessageLogModel != nil {
		if err := deps.XPayMessageLogModel.MarkVerifiedRefundProcessed(outTradeNo, openID, string(plain)); err != nil {
			return event, outTradeNo, openID, fmt.Errorf("mark refund receipt processed: %w", err)
		}
	}

	// 5. 写日志做审计与重复推送追踪。
	//    幂等保护本身依赖 applyVirtualPayOrderSuccess 内的状态机锁，
	//    本表的唯一索引仅作"重复推送计数"参考。
	if deps.XPayMessageLogModel != nil && event != "xpay_coin_pay_notify" && event != "xpay_refund_notify" {
		insErr := deps.XPayMessageLogModel.Insert(&model.XPayMessageLog{
			Event:      event,
			OpenID:     openID,
			OutTradeNo: outTradeNo,
			RawPayload: string(plain),
			Processed:  true,
		})
		if insErr != nil && !errors.Is(insErr, model.ErrXPayMessageDuplicated) {
			// 业务已成功，日志失败仅打告警；不要让"日志失败"覆盖业务成功
			log.Printf("[WXMsg] log insert err: event=%s outTradeNo=%s err=%v", event, outTradeNo, insErr)
		}
	}
	return event, outTradeNo, openID, nil
}

// 已认证的充值推送和主动确认使用相同的金额、归属和幂等校验。
func dispatchXPayEvent(ctx context.Context, receipt *xpayInnerFields, cfg *config.Config, deps VirtualPayDeps) error {
	event, outTradeNo, openID := receipt.Event, receipt.OutTradeNo, receipt.OpenID
	switch event {
	case "xpay_coin_pay_notify", "xpay_goods_deliver_notify":
		if outTradeNo == "" || deps.UserOrderModel == nil {
			return errors.New("payment notification missing order or order store")
		}
		meta, err := deps.UserOrderModel.GetVirtualPayOrderMeta(outTradeNo)
		if err != nil {
			return err
		}
		if meta.Type == "recharge" && meta.PayMode == "short_series_coin" {
			return settleVerifiedCoinReceipt(deps, cfg, meta, receipt)
		}
		if event == "xpay_coin_pay_notify" {
			return errors.New("coin receipt does not match the order payment mode")
		}
		if meta.OpenID != "" && openID != "" && meta.OpenID != openID {
			return errors.New("notification payer differs from order payer")
		}
		if meta.Type == "certification" {
			if meta.OpenID == "" || (receipt.Env != nil && *receipt.Env != orderXPayEnv(cfg, meta, "")) {
				return model.ErrCertificationPaymentMismatch
			}
			state, err := advanceVirtualPayOrder(ctx, cfg, deps, meta, "")
			if err != nil {
				return err
			}
			if state != string(virtualpay.OrderStatePaid) {
				return fmt.Errorf("certification payment not confirmed: %s", state)
			}
			return nil
		}
		if meta.OpenID == "" {
			meta.OpenID = openID
		}
		if meta.Type == "recharge" {
			if meta.OpenID == "" {
				return errors.New("missing recharge payer")
			}
			state, err := advanceVirtualPayOrder(ctx, cfg, deps, meta, "")
			if err != nil {
				return err
			}
			if state != string(virtualpay.OrderStatePaid) {
				return fmt.Errorf("recharge not confirmed: %s", state)
			}
			return nil
		}
		if err := applyVirtualPayOrderSuccess(deps, outTradeNo); err != nil {
			return err
		}
		if event == "xpay_goods_deliver_notify" {
			return reportVirtualPayGoodsDelivered(ctx, cfg, deps, meta, "")
		}
		return nil
	case "xpay_refund_notify":
		if outTradeNo == "" {
			return errors.New("refund_notify missing OutTradeNo")
		}
		return settleVerifiedRefundWithConfig(ctx, cfg, deps, receipt)
	case "xpay_complaint_notify":
		// 投诉：当前无运营对接，仅落日志由后台告警关注
		log.Printf("[WXMsg] complaint received: outTradeNo=%s", outTradeNo)
		return nil
	default:
		log.Printf("[WXMsg] unknown event: %s outTradeNo=%s", event, outTradeNo)
		return nil
	}
}

// settleVerifiedRefundReceipt only treats the refund result notification as
// settlement authority when it proves both success and the locally initiated
// refund identity. Matching final failures release the debit bound to a new
// attempt. Older or ambiguous failures are retained for reconciliation.
func settleVerifiedRefundReceipt(ctx context.Context, deps VirtualPayDeps, receipt *xpayInnerFields) error {
	return settleVerifiedRefundWithConfig(ctx, nil, deps, receipt)
}

func settleVerifiedRefundWithConfig(ctx context.Context, cfg *config.Config, deps VirtualPayDeps, receipt *xpayInnerFields) error {
	if deps.UserOrderModel == nil {
		return errors.New("UserOrderModel not injected")
	}
	if receipt.RetCode == nil {
		log.Printf("[WXMsg][资金] 退款回执缺少 RetCode，保留人工核对: orderNo=%s", receipt.OutTradeNo)
		return nil
	}
	if receipt.OrderIDConflict {
		return nil
	}
	order, err := deps.UserOrderModel.GetByOrderNo(receipt.OutTradeNo)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) && *receipt.RetCode != 0 {
			return nil
		}
		return fmt.Errorf("read refund order: %w", err)
	}
	if order.Type == "certification" {
		if cfg != nil && (strings.TrimSpace(cfg.VirtualPay.MessageToken) == "" || strings.TrimSpace(cfg.VirtualPay.MessageEncodingAESKey) == "" || strings.TrimSpace(cfg.Wechat.AppID) == "" || deps.XPayMessageLogModel == nil) {
			return model.ErrCertificationPaymentMismatch
		}
		if *receipt.RetCode != 0 {
			return nil
		}
		if err := settleCertificationRefund(ctx, cfg, deps, order, receipt); err != nil {
			return err
		}
		receipt.RefundProcessed = true
		return nil
	}
	if order.PayChannel != "virtualpay" || order.OrderNo != receipt.OutTradeNo || order.Type == "withdraw" {
		return errors.New("refund channel mismatch")
	}
	if len(receipt.Raw) != 0 && !unambiguousRefundEvidence(receipt) {
		log.Printf("[WXMsg][资金] 退款回执字段冲突，保留人工核对: orderNo=%s", order.OrderNo)
		return nil
	}
	if order.Type == "recharge" && order.SettlementVersion == model.RechargeSettlementVersionManualReview {
		log.Printf("[WXMsg][资金] 充值处于人工对账，退款保留待核对: orderNo=%s", order.OrderNo)
		return nil
	}
	if order.OpenID != "" && receipt.OpenID != "" && order.OpenID != receipt.OpenID || (order.XPayEnv != nil && receipt.Env != nil && *order.XPayEnv != *receipt.Env) {
		log.Printf("[WXMsg][资金] 退款付款人或支付环境不符，保留人工核对: orderNo=%s", order.OrderNo)
		return nil
	}
	a, err := deps.UserOrderModel.GetVirtualPayRefundAttempt(ctx, order.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read refund attempt: %w", err)
	}
	if a != nil {
		if a.Status == model.VirtualPayRefundStatusReleased && *receipt.RetCode == 0 {
			req, err := storedRefundRequest(a)
			if err != nil {
				return err
			}
			if receipt.OpenID != req.OpenID || receipt.OpenID != order.OpenID || a.ProviderOrderID == "" || receipt.WxOrderID != a.ProviderOrderID ||
				receipt.RefundFee == nil || *receipt.RefundFee != req.RefundFee || (receipt.Env != nil && *receipt.Env != req.Env) {
				return model.ErrVirtualPayRefundConflict
			}
			return deps.UserOrderModel.HoldReleasedRefundForReview(ctx, order, a, model.ReleasedRefundReceipt{
				MerchantID: receipt.MchRefundID, ProviderID: receipt.WxRefundID, FeeFen: *receipt.RefundFee, Raw: string(receipt.Raw),
			})
		}
		return settleAdminRefundReceipt(ctx, deps.UserOrderModel, a, receipt)
	}
	// Older in-flight refunds have no per-attempt debit and cannot be automatically released.
	if *receipt.RetCode != 0 {
		log.Printf("[WXMsg][资金] 微信退款失败回执，保留 refunding 待核对: orderNo=%s retCode=%d retMsg=%s",
			receipt.OutTradeNo, *receipt.RetCode, receipt.RetMsg)
		return nil
	}

	identity, err := deps.UserOrderModel.GetVirtualPayRefundIdentity(receipt.OutTradeNo)
	if err != nil {
		return fmt.Errorf("read local refund identity: %w", err)
	}
	if identity.Status == "success" && identity.MchRefundID == "" {
		return settleExternalRefundReceipt(ctx, deps, order, receipt, identity)
	}
	if identity.Status != "refunding" && identity.Status != "refunded" {
		log.Printf("[WXMsg][资金] 退款成功回执与本地状态冲突，保留人工核对: orderNo=%s status=%s", receipt.OutTradeNo, identity.Status)
		return nil
	}
	if receipt.RefundFee == nil || *receipt.RefundFee <= 0 || identity.AmountFen <= 0 || *receipt.RefundFee != identity.AmountFen {
		var receiptFen int64
		if receipt.RefundFee != nil {
			receiptFen = *receipt.RefundFee
		}
		log.Printf("[WXMsg][资金] 退款成功回执缺少可核验整单金额或金额不符，保留人工核对: orderNo=%s receiptFen=%d orderFen=%d",
			receipt.OutTradeNo, receiptFen, identity.AmountFen)
		return nil
	}

	if !identity.MatchesRefundIDs(receipt.MchRefundID, receipt.WxRefundID) {
		log.Printf("[WXMsg][资金] 退款成功回执缺少可核验退款号或退款号冲突，保留人工核对: orderNo=%s", receipt.OutTradeNo)
		return nil
	}
	if deps.XPayMessageLogModel != nil && len(receipt.Raw) > 0 {
		if err := deps.XPayMessageLogModel.PinVerifiedRefundReceipt(receipt.OutTradeNo, receipt.OpenID, string(receipt.Raw)); err != nil {
			return err
		}
	}
	if err := SettleVirtualPayRefundCompleted(ctx, deps, order, receipt); err != nil {
		return err
	}
	receipt.RefundProcessed = true
	return nil
}

// A refund started outside this system (merchant platform, App Store) has no
// local attempt to settle. The payer already has the money back, so a settled
// order is closed the way the previous handler closed it. The stones it
// credited are left alone and raised with operations.
func settleExternalRefundReceipt(ctx context.Context, deps VirtualPayDeps, order *model.UserOrder, receipt *xpayInnerFields, identity *model.VirtualPayRefundIdentity) error {
	receiptFen := int64(0)
	if receipt.RefundFee != nil {
		receiptFen = *receipt.RefundFee
	}
	// Only a whole-order refund from the order's payer closes the order:
	// anything else needs a person.
	if receiptFen <= 0 || identity.AmountFen != receiptFen || order.OpenID == "" || receipt.OpenID != order.OpenID ||
		(receipt.MchRefundID == "" && receipt.WxRefundID == "") {
		log.Printf("[WXMsg][资金] 微信侧发起的退款与订单不符，保留人工核对: orderNo=%s receiptFen=%d orderFen=%d",
			receipt.OutTradeNo, receiptFen, identity.AmountFen)
		return nil
	}
	if deps.XPayMessageLogModel != nil && len(receipt.Raw) > 0 {
		if err := deps.XPayMessageLogModel.PinVerifiedRefundReceipt(receipt.OutTradeNo, receipt.OpenID, string(receipt.Raw)); err != nil {
			return err
		}
	}
	if err := SettleVirtualPayRefundCompleted(ctx, deps, order, receipt); err != nil {
		return fmt.Errorf("close externally refunded order: %w", err)
	}
	log.Printf("[WXMsg][资金] 微信侧发起的退款已收尾，灵石未回收: orderNo=%s userID=%d stones=%d refundFen=%d",
		receipt.OutTradeNo, order.UserID, order.Amount, receiptFen)
	receipt.RefundProcessed = true
	return nil
}

// The coin notification attests the purchased quantity and unit price.
// OrigPrice is the per-coin list price in fen while ActualPrice is the total
// paid in fen; comparing them directly would reject every multi-coin order.
// Never use a user's aggregate balance to decide whether this individual
// recharge has been paid.
func settleVerifiedCoinReceipt(deps VirtualPayDeps, cfg *config.Config, meta *model.VirtualPayOrderMeta, receipt *xpayInnerFields) error {
	if receipt.Event != "xpay_coin_pay_notify" || receipt.OutTradeNo != meta.OrderNo {
		return errors.New("coin receipt does not match order")
	}
	if receipt.OpenID == "" || receipt.Env == nil || receipt.CoinInfo == nil {
		return errors.New("coin receipt missing payer, environment or quantity")
	}
	// Old orders did not persist the signed environment. In a mixed sandbox
	// deployment a missing environment cannot establish which wallet it used.
	validEnv := *receipt.Env == 0 && !cfg.VirtualPay.SandboxMode
	if meta.XPayEnv != nil {
		validEnv = (*meta.XPayEnv == 0 || *meta.XPayEnv == 1) && *receipt.Env == *meta.XPayEnv
	}
	info := receipt.CoinInfo
	if !validEnv || meta.OpenID != receipt.OpenID || info.Quantity <= 0 || info.Quantity != meta.Amount || invalidCoinReceiptPrices(info) {
		if _, err := deps.UserOrderModel.MarkRechargeSettlementReview(meta.OrderNo); err != nil {
			return fmt.Errorf("mark inconsistent coin receipt for review: %w", err)
		}
		return fmt.Errorf("%w: coin receipt differs from the frozen recharge", model.ErrRechargeSettlementRequiresReview)
	}
	if err := applyVirtualPayOrderSuccess(deps, meta.OrderNo); err != nil {
		return err
	}
	if deps.XPayMessageLogModel != nil {
		if err := deps.XPayMessageLogModel.MarkProcessed(meta.OrderNo, receipt.Event); err != nil {
			return fmt.Errorf("acknowledge verified coin receipt: %w", err)
		}
	}
	return nil
}

// invalidCoinReceiptPrices rejects malformed or contradictory price fields.
// Missing price fields are tolerated for older receipts. OrigPrice is the
// per-coin price and ActualPrice is the total paid, so ActualPrice may not
// exceed Quantity × OrigPrice.
func invalidCoinReceiptPrices(info *xpayCoinInfo) bool {
	if info == nil {
		return true
	}
	if info.OrigPrice != nil && *info.OrigPrice <= 0 {
		return true
	}
	if info.ActualPrice != nil && *info.ActualPrice <= 0 {
		return true
	}
	if info.OrigPrice == nil || info.ActualPrice == nil {
		return false
	}
	if info.Quantity > math.MaxInt64 / *info.OrigPrice {
		return true
	}
	return *info.ActualPrice > info.Quantity**info.OrigPrice
}

func advanceCoinRecharge(cfg *config.Config, deps VirtualPayDeps, meta *model.VirtualPayOrderMeta) (string, error) {
	if deps.XPayMessageLogModel == nil {
		return string(virtualpay.OrderStatePaying), nil
	}
	var payload string
	var err error
	if meta.Status == "cancelled" {
		if !validXPayEnv(meta.XPayEnv) || meta.OpenID == "" || deps.UserOrderModel == nil || deps.XPayMessageLogModel.DB != deps.UserOrderModel.DB {
			return "REVIEW", model.ErrRechargeSettlementRequiresReview
		}
		payload, err = deps.XPayMessageLogModel.PendingCoinReceipt(meta.OrderNo, meta.OpenID)
	} else {
		payload, err = deps.XPayMessageLogModel.VerifiedCoinReceipt(meta.OrderNo)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return string(virtualpay.OrderStatePaying), nil
	}
	if err != nil {
		return "", fmt.Errorf("read verified coin receipt: %w", err)
	}
	receipt, err := extractInnerFields([]byte(payload))
	if err != nil {
		return "", err
	}
	if err = settleVerifiedCoinReceipt(deps, cfg, meta, receipt); err != nil {
		return "", err
	}
	return string(virtualpay.OrderStatePaid), nil
}

// A signed refund may be delivered repeatedly with a different RetryTimes.
// Pin the first matching success before the business transaction. Subsequent
// deliveries may finish it, but cannot replace its refund identity.
func settleCertificationRefund(ctx context.Context, cfg *config.Config, deps VirtualPayDeps, order *model.UserOrder, r *xpayInnerFields) error {
	if deps.CertificationModel == nil || deps.CertificationModel.DB != deps.UserOrderModel.DB ||
		r.Event != "xpay_refund_notify" || order.OrderNo != r.OutTradeNo || order.PayChannel != "virtualpay" || order.PayMode != "short_series_goods" ||
		order.OpenID == "" || order.OpenID != r.OpenID || r.RefundFee == nil || *r.RefundFee <= 0 || *r.RefundFee > order.AmountFen ||
		(r.MchRefundID == "" && r.WxRefundID == "") || len(r.MchRefundID) > 64 || len(r.WxRefundID) > 64 ||
		r.MchRefundID != strings.TrimSpace(r.MchRefundID) || r.WxRefundID != strings.TrimSpace(r.WxRefundID) {
		return model.ErrCertificationPaymentMismatch
	}
	appID := parseCertificationApplicationID(order.Description)
	if appID <= 0 || order.Description != fmt.Sprintf("certification:%d", appID) {
		return model.ErrCertificationPaymentMismatch
	}
	app, err := deps.CertificationModel.GetByID(appID)
	if err != nil {
		return err
	}
	if app.UserID != order.UserID || !app.MatchesProduct(order.ProductID) {
		return model.ErrCertificationPaymentMismatch
	}
	meta, err := deps.UserOrderModel.GetVirtualPayOrderMeta(order.OrderNo)
	if err != nil {
		return err
	}
	if meta.XPayEnv == nil || (*meta.XPayEnv != 0 && *meta.XPayEnv != 1) || (r.Env != nil && *r.Env != *meta.XPayEnv) ||
		meta.UserID != order.UserID || meta.Type != order.Type || meta.OpenID != order.OpenID || meta.AmountFen != order.AmountFen || meta.ProductID != order.ProductID || meta.PayMode != order.PayMode {
		return model.ErrCertificationPaymentMismatch
	}
	if deps.XPayMessageLogModel != nil {
		if deps.XPayMessageLogModel.DB != deps.UserOrderModel.DB || !unambiguousRefundEvidence(r) {
			return model.ErrCertificationPaymentMismatch
		}
	}
	env := *meta.XPayEnv
	if r.Env == nil || *r.RefundFee != meta.AmountFen {
		if err := verifyCertificationRefundOrder(ctx, cfg, deps, meta, r); err != nil {
			return err
		}
	}
	if logs := deps.XPayMessageLogModel; logs != nil {
		raw, legacy, err := logs.PinCertificationRefundReceipt(ctx, order.OrderNo, r.OpenID, string(r.Raw))
		if err != nil {
			return err
		}
		pinned, err := extractInnerFields([]byte(raw))
		if err != nil || !unambiguousRefundEvidence(pinned) || pinned.Event != r.Event || pinned.RetCode == nil || *pinned.RetCode != 0 || pinned.OrderIDConflict ||
			pinned.OutTradeNo != order.OrderNo || pinned.OpenID != r.OpenID || (pinned.Env != nil && *pinned.Env != env) ||
			pinned.MchRefundID != r.MchRefundID || pinned.WxRefundID != r.WxRefundID || pinned.WxOrderID != r.WxOrderID ||
			pinned.RefundFee == nil || *pinned.RefundFee != *r.RefundFee {
			return model.ErrCertificationPaymentMismatch
		}
		if legacy {
			if !r.verifiedPush || pinned.Env == nil || r.Env == nil {
				return model.ErrCertificationPaymentReview
			}
			if err := logs.ReopenLegacyRefund(ctx, order.OrderNo, r.OpenID, raw); err != nil {
				return err
			}
		}
	}
	if *r.RefundFee != meta.AmountFen {
		return deps.CertificationModel.CompleteDiscountedRefund(order, appID, meta.AmountFen, *r.RefundFee, r.OpenID, env, r.MchRefundID, r.WxRefundID)
	}
	return deps.CertificationModel.CompleteRefund(order, appID, *r.RefundFee, r.OpenID, env, r.MchRefundID, r.WxRefundID)
}

func unambiguousRefundEvidence(r *xpayInnerFields) bool {
	fields, err := model.DecodeIntentObject(r.Raw)
	if err != nil {
		return false
	}
	seen := map[string]bool{}
	for key := range fields {
		name := strings.ToLower(strings.ReplaceAll(key, "_", ""))
		if seen[name] || (name == "env" && r.Env == nil) {
			return false
		}
		seen[name] = true
	}
	return true
}

// The documented xpay_refund_notify does not guarantee Env. In that case
// bind WxOrderId to the original payment queried in the frozen environment.
// Discounted payments also require proof that the entire actual payment was
// returned, never just a partial amount that happens to match a notification.
func verifyCertificationRefundOrder(ctx context.Context, cfg *config.Config, deps VirtualPayDeps, meta *model.VirtualPayOrderMeta, r *xpayInnerFields) error {
	if cfg == nil || r.WxOrderID == "" || deps.XPayMessageLogModel == nil {
		return model.ErrCertificationPaymentMismatch
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	get := deps.GetAccessToken
	if get == nil {
		get = func(id, secret string) (string, error) { return function.GetAccessTokenContext(ctx, id, secret) }
	}
	token, err := get(cfg.Wechat.AppID, cfg.Wechat.AppSecret)
	if err != nil || token == "" || ctx.Err() != nil {
		return model.ErrCertificationPaymentReview
	}
	query := deps.QueryVirtualPayOrder
	if query == nil {
		query = virtualpay.QueryCertificationRefundOrder
	}
	env := *meta.XPayEnv
	p, err := query(ctx, token, virtualpay.QueryOrderRequest{OpenID: meta.OpenID, OutTradeNo: meta.OrderNo, Env: env})
	if err != nil || p == nil || p.ErrCode != 0 || ctx.Err() != nil {
		return model.ErrCertificationPaymentReview
	}
	switch p.State {
	case virtualpay.OrderStatePaid, virtualpay.OrderStateDelivering, virtualpay.OrderStateDelivered, virtualpay.OrderStateRefundRecorded, virtualpay.OrderStateUserRefunded:
	default:
		return model.ErrCertificationPaymentMismatch
	}
	// Compare the exact integer amounts with the authenticated wire payload
	// as well as the parsed response. A second envelope or a conflicting
	// representation of a fee must not authorize a discounted refund.
	fields, err := model.DecodeIntentObject(p.Raw)
	proof, ok := fields["order"].(map[string]any)
	if err != nil || !ok || proof["paid_fee"] != json.Number(strconv.FormatInt(*r.RefundFee, 10)) ||
		proof["order_fee"] != json.Number(strconv.FormatInt(meta.AmountFen, 10)) {
		return model.ErrCertificationPaymentMismatch
	}
	if p.OrderID != meta.OrderNo || p.WxOrderID != r.WxOrderID || p.EnvType == nil || *p.EnvType != env+1 ||
		p.OrderType == nil || (*p.OrderType != 0 && *p.OrderType != 7) || p.LeftFee == nil || *p.LeftFee != 0 || p.PaidFee == nil || *p.PaidFee != *r.RefundFee ||
		checkCertificationPaymentEvidence(meta, p, env) != nil {
		return model.ErrCertificationPaymentMismatch
	}
	return nil
}
