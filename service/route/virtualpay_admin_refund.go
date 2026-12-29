package route

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"

	"service/component/virtualpay"
	"service/config"
	"service/function"
	"service/model"
)

type adminRefundInput struct {
	Reason           string `json:"reason"`
	ExpectedFee      *int64 `json:"expected_refund_fee_fen"`
	RetryOriginal    bool   `json:"retry_original"`
	ExpectedRefundID string `json:"expected_refund_id"`
	PreviousRefundID string `json:"previous_refund_id"`
}

type virtualPayRefundQuote struct {
	token     string
	env       int
	paidFen   int64
	couponFen int64
	wxOrderID string
}

func originalRefundEnv(meta *model.VirtualPayOrderMeta, deps VirtualPayDeps) (int, error) {
	if meta.XPayEnv != nil && (*meta.XPayEnv == 0 || *meta.XPayEnv == 1) {
		return *meta.XPayEnv, nil
	}
	if meta.XPayEnv == nil && deps.XPayMessageLogModel != nil {
		raw, err := deps.XPayMessageLogModel.VerifiedCoinReceipt(meta.OrderNo)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, fmt.Errorf("读取原支付回执失败: %w", err)
		}
		if err == nil {
			r, parseErr := extractInnerFields([]byte(raw))
			if parseErr == nil && r.Event == "xpay_coin_pay_notify" && r.OutTradeNo == meta.OrderNo && r.OpenID == meta.OpenID &&
				r.CoinInfo != nil && r.CoinInfo.Quantity == meta.Amount && r.Env != nil && (*r.Env == 0 || *r.Env == 1) {
				return *r.Env, nil
			}
		}
	}
	return 0, errVirtualPayRefundBadRequest("原单支付环境缺少可核验记录，请核对原始支付回执")
}

func refundAccessToken(ctx context.Context, cfg *config.Config, deps VirtualPayDeps, env int, submit bool) (string, error) {
	if (submit && deps.SubmitVirtualPayRefund == nil) || (!submit && deps.QueryVirtualPayOrder == nil) {
		channel := virtualpay.Get()
		if !channel.Enabled {
			return "", errors.New("微信虚拟支付未启用，无法退款")
		}
		if _, err := channel.AppKeyForEnv(env); err != nil {
			return "", fmt.Errorf("原支付环境不可用，无法退款: %w", err)
		}
	}
	get := deps.GetAccessToken
	if get == nil {
		get = func(appID, secret string) (string, error) { return function.GetAccessTokenContext(ctx, appID, secret) }
	}
	token, err := get(cfg.Wechat.AppID, cfg.Wechat.AppSecret)
	if err != nil || token == "" {
		return "", errors.New("未能取得微信访问凭证，请稍后重试")
	}
	return token, nil
}

func quoteVirtualPayRefund(ctx context.Context, cfg *config.Config, deps VirtualPayDeps, order *model.UserOrder, submit bool) (*virtualPayRefundQuote, error) {
	if pending, err := deps.UserOrderModel.HasPendingRefundSuccess(ctx, order.OrderNo); err != nil {
		return nil, err
	} else if pending {
		return nil, errVirtualPayRefundBadRequest("微信已返回退款成功回执，请先核对订单和退款工单，暂停再次退款")
	}
	meta, err := deps.UserOrderModel.GetVirtualPayOrderMeta(order.OrderNo)
	if err != nil {
		return nil, err
	}
	env, err := originalRefundEnv(meta, deps)
	if err != nil {
		return nil, err
	}
	token, err := refundAccessToken(ctx, cfg, deps, env, submit)
	if err != nil {
		return nil, err
	}
	query := deps.QueryVirtualPayOrder
	if query == nil {
		query = virtualpay.QueryOrder
	}
	paid, err := query(ctx, token, virtualpay.QueryOrderRequest{OpenID: meta.OpenID, OutTradeNo: meta.OrderNo, Env: env})
	if err != nil {
		return nil, fmt.Errorf("微信原支付单查验失败，请核对原始现金支付记录: %w", err)
	}
	if paid == nil || paid.OrderType == nil {
		return nil, errVirtualPayRefundBadRequest("微信未返回可核验的原现金支付单，请人工核对")
	}
	if *paid.OrderType == 7 || *paid.OrderType == 8 {
		return nil, errVirtualPayRefundBadRequest("这笔订单来自 iOS，请由付款人在 App Store 申请退款")
	}
	// The query uses request env 0/1. The order response uses env_type 1/2.
	validStatus := paid.ProviderStatus != nil && *paid.ProviderStatus >= 2 && *paid.ProviderStatus <= 4
	validEnv := paid.EnvType != nil && *paid.EnvType == env+1
	if *paid.OrderType != 0 || !validStatus || !validEnv || paid.OrderID != meta.OrderNo ||
		paid.WxOrderID == "" || (paid.OpenID != "" && paid.OpenID != meta.OpenID) {
		return nil, errVirtualPayRefundBadRequest("微信原单的付款人、订单号或支付状态无法核实，请人工核对")
	}
	if paid.PayTime <= 0 || time.Unix(paid.PayTime, 0).After(time.Now().Add(5*time.Minute)) {
		return nil, errVirtualPayRefundBadRequest("微信原单支付时间无法核实，请人工核对")
	}
	if time.Since(time.Unix(paid.PayTime, 0)) > 365*24*time.Hour {
		return nil, errVirtualPayRefundBadRequest("原支付已超过微信主动退款期限，请人工核对")
	}
	evidence := &model.WechatOrderEvidence{OrderFeeFen: paid.OrderFee, PaidFeeFen: paid.PaidFee, CouponFeeFen: paid.CouponFee}
	if paid.PaidFee == nil || *paid.PaidFee > meta.AmountFen || model.ComparePaidAmount(meta.AmountFen, evidence) != model.AmountMatchMatch ||
		paid.LeftFee == nil || *paid.LeftFee != *paid.PaidFee {
		return nil, errVirtualPayRefundBadRequest("微信实付、优惠或剩余可退金额不足以核实整笔退款，请人工核对")
	}
	var couponFen int64
	if paid.CouponFee != nil {
		couponFen = *paid.CouponFee
	}
	return &virtualPayRefundQuote{token: token, env: env, paidFen: *paid.PaidFee, couponFen: couponFen, wxOrderID: paid.WxOrderID}, nil
}

func storedRefundRequest(a *model.VirtualPayRefundAttempt) (virtualpay.RefundOrderRequest, error) {
	var req virtualpay.RefundOrderRequest
	if err := json.Unmarshal(a.RequestJSON, &req); err != nil || req.RefundOrderID != a.RefundID || req.OrderID != a.OrderNo ||
		req.OpenID == "" || req.RefundFee <= 0 || req.LeftFee != req.RefundFee || (req.Env != 0 && req.Env != 1) {
		return req, errors.New("退款记录与原请求不一致，请按原退款号核对")
	}
	return req, nil
}

func adminRefundResult(a *model.VirtualPayRefundAttempt) (*virtualPayRefundResult, error) {
	req, err := storedRefundRequest(a)
	if err != nil {
		return nil, err
	}
	result := &virtualPayRefundResult{OrderNo: a.OrderNo, OutRefundNo: a.RefundID, RefundAmount: a.Amount, RefundFeeFen: req.RefundFee,
		OldStones: a.PreviousStones, NewStones: a.RemainingStones, Status: "refunding", RequestStatus: a.Status}
	switch a.Status {
	case model.VirtualPayRefundStatusReserved:
		result.Message = "已预扣灵石，微信受理结果待核对，请保留原退款号"
	case model.VirtualPayRefundStatusRetryable:
		result.Message = "微信提示退款处理中，稍后可按同一退款号和原参数重试"
	case model.VirtualPayRefundStatusConfirmed:
		result.Message = "已收到并核实微信退款成功回执，等待完成本地结算。可在推送日志重放该回执"
	case model.VirtualPayRefundStatusAccepted:
		result.Message = "微信已受理，等待退款结果回执"
	case model.VirtualPayRefundStatusCompleted:
		result.Message = "微信退款成功回执已核对，退款已完成"
		result.Status = "refunded"
	case model.VirtualPayRefundStatusReleased:
		result.Message = "微信已明确拒绝或退款失败，预扣灵石已返还"
		result.Status = "success"
	default:
		return nil, errors.New("退款记录状态异常，请人工核对")
	}
	return result, nil
}

// 管理端主动退款默认不开放：发起退款会预扣灵石并向微信真实退款，整套流程
// 要先在真实渠道验证。微信侧发起的退款回执照常收尾，不受此开关影响。
func requireAdminRefundEnabled(cfg *config.Config) error {
	if cfg == nil || !cfg.VirtualPay.AdminRefundEnabled {
		return errVirtualPayRefundBadRequest("主动退款功能尚未开放")
	}
	return nil
}

func refundVirtualPayRechargeOrder(ctx context.Context, cfg *config.Config, deps VirtualPayDeps, orderID int64, input adminRefundInput) (*virtualPayRefundResult, error) {
	if err := requireAdminRefundEnabled(cfg); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if deps.UserOrderModel == nil || deps.UserModel == nil {
		return nil, errors.New("虚拟支付退款服务未初始化")
	}
	db := deps.UserOrderModel.DB
	if db == nil || db != deps.UserModel.DB || (deps.StoneRecordModel != nil && db != deps.StoneRecordModel.DB) || (deps.UserMembershipModel != nil && db != deps.UserMembershipModel.DB) {
		return nil, errors.New("退款订单、钱包、流水与会员必须使用同一数据库")
	}
	order, err := deps.UserOrderModel.GetByID(orderID)
	if err != nil {
		return nil, err
	}
	m := deps.UserOrderModel
	existing, err := m.GetVirtualPayRefundAttempt(ctx, order.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("读取原退款请求失败: %w", err)
	}
	if existing != nil {
		if blocked, err := m.HasRefundConflict(ctx, order.OrderNo); err != nil {
			return nil, err
		} else if blocked {
			return nil, errVirtualPayRefundBadRequest("另有退款成功回执与本单预扣冲突，已冻结待人工核对")
		}
	}
	if input.RetryOriginal {
		if existing == nil || existing.RefundID != input.ExpectedRefundID || input.ExpectedRefundID == "" {
			return nil, errVirtualPayRefundBadRequest("原退款号已变化，请重新核对订单")
		}
		if existing.Status != model.VirtualPayRefundStatusRetryable {
			return adminRefundResult(existing)
		}
		req, err := storedRefundRequest(existing)
		if err != nil {
			return nil, err
		}
		if order.Status != "refunding" || order.Type != "recharge" || order.OrderCategory != "recharge" || order.PayMode != "short_series_coin" || order.PayChannel != "virtualpay" ||
			order.UserID != existing.UserID || order.Amount != existing.Amount || req.OrderID != order.OrderNo || req.OpenID != order.OpenID || req.RefundFee > order.AmountFen ||
			(order.XPayEnv != nil && *order.XPayEnv != req.Env) ||
			(order.SettlementVersion != model.RechargeSettlementVersionAtomic && order.SettlementVersion != model.RechargeSettlementVersionLegacyVerified) {
			return nil, errVirtualPayRefundBadRequest("原退款与充值凭证不一致，请人工对账")
		}
		token, err := refundAccessToken(ctx, cfg, deps, req.Env, true)
		if err != nil {
			return nil, err
		}
		claimed, err := m.ClaimVirtualPayRefundRetry(ctx, order, existing.RefundID)
		if err != nil {
			return nil, err
		}
		if !claimed {
			return reloadAdminRefund(ctx, m, orderID, existing.RefundID)
		}
		return submitAdminRefund(ctx, deps, existing, req, token, existing.ProviderOrderID, false)
	}
	if existing != nil && (existing.Status != model.VirtualPayRefundStatusReleased || input.PreviousRefundID != existing.RefundID) {
		return adminRefundResult(existing)
	}
	balance, err := deps.UserModel.GetStones(order.UserID)
	if err != nil {
		return nil, err
	}
	if err = validateVirtualPayRechargeRefund(order, balance); err != nil {
		return nil, err
	}
	reason := strings.TrimSpace(input.Reason)
	if len(reason) > 1024 {
		return nil, errVirtualPayRefundBadRequest("退款原因超过 1024 字节，请缩短后提交")
	}
	if reason == "" {
		reason = "运营后台退款"
	}
	quote, err := quoteVirtualPayRefund(ctx, cfg, deps, order, true)
	if err != nil {
		return nil, err
	}
	if input.ExpectedFee != nil && *input.ExpectedFee != quote.paidFen {
		return nil, errVirtualPayRefundBadRequest("可退金额与预览不一致，请重新打开退款预览")
	}
	id := strings.ReplaceAll(uuid.NewString(), "-", "")
	req := virtualpay.RefundOrderRequest{
		OpenID: order.OpenID, OrderID: order.OrderNo, RefundOrderID: id, Env: quote.env,
		LeftFee: quote.paidFen, RefundFee: quote.paidFen,
		BizMeta: reason, RefundReason: 2, ReqFrom: 1,
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	a, err := m.ReserveVirtualPayRefund(ctx, orderID, id, raw, model.VirtualPayRefundReserveOptions{PreviousRefundID: input.PreviousRefundID, ProviderOrderID: quote.wxOrderID, ExpectedOrder: order})
	if errors.Is(err, model.ErrVirtualPayRefundConflict) {
		return nil, errVirtualPayRefundBadRequest("退款凭据已变化，请核对订单和回执后再操作")
	}
	if err != nil {
		return nil, err
	}
	if !a.Created {
		return adminRefundResult(a)
	}
	return submitAdminRefund(ctx, deps, a, req, quote.token, quote.wxOrderID, true)
}

func reloadAdminRefund(ctx context.Context, m *model.UserOrderModel, orderID int64, refundID string) (*virtualPayRefundResult, error) {
	a, err := m.GetVirtualPayRefundAttemptByID(ctx, orderID, refundID)
	if err != nil {
		return nil, err
	}
	return adminRefundResult(a)
}

func submitAdminRefund(ctx context.Context, deps VirtualPayDeps, a *model.VirtualPayRefundAttempt, req virtualpay.RefundOrderRequest, token, originalWxID string, first bool) (*virtualPayRefundResult, error) {
	// The callback can finish after the reservation commits, before the
	// HTTP request starts. Never submit on stale or disputed ownership.
	if ready, err := deps.UserOrderModel.CanSendReservedRefund(ctx, a); err != nil {
		return nil, err
	} else if !ready {
		return nil, errVirtualPayRefundBadRequest("退款凭据已变化，未重新发送，请人工核对")
	}
	submit := deps.SubmitVirtualPayRefund
	if submit == nil {
		submit = virtualpay.SubmitRefundOrder
	}
	resp, sendErr := submit(ctx, token, req)
	// A disconnected admin browser must not cancel recording the provider decision.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	m := deps.UserOrderModel
	var apiErr *virtualpay.APIError
	var transitionErr error
	switch {
	case sendErr == nil && resp != nil && resp.RefundOrderID == a.RefundID && resp.PayOrderID == a.OrderNo && resp.RefundWxOrderID != "" && resp.PayWxOrderID != "" && (originalWxID == "" || originalWxID == resp.PayWxOrderID):
		transitionErr = m.MarkVirtualPayRefundAccepted(save, a.OrderID, a.RefundID, resp.RefundWxOrderID, resp.PayWxOrderID)
	case errors.As(sendErr, &apiErr):
		switch apiErr.Code {
		case 268490014:
			transitionErr = m.SetVirtualPayRefundRetryable(save, a.OrderID, a.RefundID)
		case 268490013, 268490016:
			// A first, explicitly rejected submission has no earlier ambiguous send.
			// A retry following 268490014 retains its prior in-flight intent.
			if first {
				transitionErr = m.ReleaseVirtualPayRefund(save, a.OrderID, a.RefundID, fmt.Sprintf("微信拒绝本次退款 %d", apiErr.Code))
			}

		}
	default:
		log.Printf("[VirtualPay] 退款受理结果未知，请核对原退款号 orderID=%d refundID=%s", a.OrderID, a.RefundID)
	}
	// A signed callback can settle concurrently, before the HTTP response.
	if transitionErr != nil && !errors.Is(transitionErr, model.ErrVirtualPayRefundStaleAttempt) && !errors.Is(transitionErr, model.ErrVirtualPayRefundConflict) {
		return nil, fmt.Errorf("保存退款结果失败，请先核对原退款号 %s: %w", a.RefundID, transitionErr)
	}
	result, err := reloadAdminRefund(save, m, a.OrderID, a.RefundID)
	if err == nil && apiErr != nil && apiErr.Code == 268490016 && (result.RequestStatus == model.VirtualPayRefundStatusReserved || result.RequestStatus == model.VirtualPayRefundStatusReleased) {
		query := deps.QueryVirtualPayOrder
		if query == nil {
			query = virtualpay.QueryOrder
		}
		recheck, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		current, queryErr := query(recheck, token, virtualpay.QueryOrderRequest{OpenID: req.OpenID, OutTradeNo: req.OrderID, Env: req.Env})
		note := "微信提示可退金额变化，请核对原单"
		if queryErr == nil && current != nil && current.OrderID == a.OrderNo && current.WxOrderID == a.ProviderOrderID && current.LeftFee != nil && *current.LeftFee >= 0 {
			note = fmt.Sprintf("微信原单当前可退 %d 分，请核对原现金支付", *current.LeftFee)
		}
		result.Message += "。" + note
	}
	return result, err
}

type adminRefundInspection struct {
	OrderNo     string `json:"order_no"`
	WechatState string `json:"wechat_state"`
	Settled     bool   `json:"settled"`
	CanRetry    bool   `json:"can_retry"`
	RefundID    string `json:"out_refund_no,omitempty"`
	Message     string `json:"message"`
}

func inspectAdminRefund(ctx context.Context, cfg *config.Config, deps VirtualPayDeps, orderID int64) (*adminRefundInspection, error) {
	order, err := deps.UserOrderModel.GetByID(orderID)
	if err != nil {
		return nil, err
	}
	if order.Status != "refunding" && order.Status != "refunded" {
		return nil, errVirtualPayRefundBadRequest("当前订单未处于退款中，请刷新订单")
	}
	result := &adminRefundInspection{OrderNo: order.OrderNo, Settled: order.Status == "refunded"}
	if result.Settled {
		result.Message = "已核对退款成功回执"
		return result, nil
	}
	a, err := deps.UserOrderModel.GetVirtualPayRefundAttempt(ctx, orderID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if a != nil {
		detail, err := adminRefundResult(a)
		if err != nil {
			return nil, err
		}
		result.RefundID, result.CanRetry, result.Message = a.RefundID, a.Status == model.VirtualPayRefundStatusRetryable, detail.Message
		result.Settled = detail.Status == "refunded"
	}
	if blocked, err := deps.UserOrderModel.HasRefundConflict(ctx, order.OrderNo); err != nil {
		return nil, err
	} else if blocked {
		result.CanRetry = false
		result.Message = "另有退款成功回执与本单预扣冲突，已冻结待人工核对"
		return result, nil
	}
	state, err := verifyRefundingOrderAgainstWechat(ctx, cfg, deps, order.OrderNo)
	if err != nil {
		if a == nil {
			return nil, err
		}
		result.Message += "。暂未取得原支付单最新状态"
		return result, nil
	}
	result.WechatState = string(state)
	if result.Message == "" {
		result.Message = "已查原支付单，等待与退款号匹配的退款回执"
	}
	return result, nil
}

// Delivery timestamps and retry counters are transport metadata. Keep
// the originally authenticated bytes, but accept redelivery only when every
// authoritative business field still matches.
func (r *xpayInnerFields) sameRefundDelivery(saved string) bool {
	prior, err := extractInnerFields([]byte(saved))
	return err == nil && prior != nil && !prior.OrderIDConflict && unambiguousRefundEvidence(prior) &&
		prior.Event == r.Event && prior.OutTradeNo == r.OutTradeNo && prior.OpenID == r.OpenID &&
		prior.WxOrderID == r.WxOrderID && prior.MchRefundID == r.MchRefundID && prior.WxRefundID == r.WxRefundID &&
		prior.RefundFee != nil && r.RefundFee != nil && *prior.RefundFee == *r.RefundFee &&
		prior.RetCode != nil && r.RetCode != nil && *prior.RetCode == 0 && *r.RetCode == 0 &&
		(prior.Env == nil && r.Env == nil || prior.Env != nil && r.Env != nil && *prior.Env == *r.Env)
}

func settleAdminRefundReceipt(ctx context.Context, m *model.UserOrderModel, a *model.VirtualPayRefundAttempt, r *xpayInnerFields) error {
	req, err := storedRefundRequest(a)
	if err != nil {
		return err
	}
	if r.OpenID != req.OpenID || a.ProviderOrderID == "" || r.WxOrderID != a.ProviderOrderID ||
		(r.Env != nil && *r.Env != req.Env) || r.RefundFee == nil || *r.RefundFee != req.RefundFee {
		log.Printf("[VirtualPay] 退款回执与原支付或实付金额不符，留存待核对 orderID=%d", a.OrderID)
		return nil
	}
	merchantMatch := r.MchRefundID != "" && r.MchRefundID == a.RefundID
	providerMatch := r.WxRefundID != "" && a.ProviderRefundID != "" && r.WxRefundID == a.ProviderRefundID
	if (!merchantMatch && !providerMatch) || (r.MchRefundID != "" && !merchantMatch) ||
		(r.WxRefundID != "" && a.ProviderRefundID != "" && !providerMatch) {
		log.Printf("[VirtualPay] 退款号与当前申请不符，留存待核对 orderID=%d", a.OrderID)
		// A freshly acquired hold can own the order by the time the earlier
		// success is dispatched. Only a durable review can ACK that delivery.
		if *r.RetCode == 0 && (r.MchRefundID != "" || r.WxRefundID != "") {
			if r.verifiedPush && len(r.Raw) > 0 {
				return m.HoldConflictingRefundForReview(ctx, a, r.OpenID, model.ReleasedRefundReceipt{
					MerchantID: r.MchRefundID, ProviderID: r.WxRefundID, FeeFen: *r.RefundFee, Raw: string(r.Raw),
				}, r.sameRefundDelivery)
			}
			return model.ErrVirtualPayRefundConflict
		}
		return nil
	}
	providerID := r.WxRefundID
	if providerID == "" {
		providerID = a.ProviderRefundID
	}
	if *r.RetCode == 0 {
		if a.Status != model.VirtualPayRefundStatusCompleted {
			if err = m.PinVirtualPayRefundSuccess(ctx, a.OrderID, a.RefundID, providerID, r.OpenID, string(r.Raw)); err != nil {
				if !errors.Is(err, model.ErrVirtualPayRefundStaleAttempt) && !errors.Is(err, model.ErrVirtualPayRefundConflict) {
					return err
				}
				// A simultaneous matching callback may already have finalized this attempt.
			}
		}
		err = m.CompleteVirtualPayRefund(ctx, a.OrderID, a.RefundID, providerID)
		if err == nil {
			r.RefundProcessed = true
		}
	} else {
		// The matched failure and returned hold are archived together for this attempt.
		err = m.FailVirtualPayRefund(ctx, a.OrderID, a.RefundID, providerID, fmt.Sprintf("微信退款失败回执 %d", *r.RetCode), string(r.Raw))
		r.RefundReleased = err == nil
	}
	if errors.Is(err, model.ErrVirtualPayRefundConflict) || errors.Is(err, model.ErrVirtualPayRefundStaleAttempt) {
		log.Printf("[VirtualPay] 退款回执已过期或与已处理记录冲突 orderID=%d", a.OrderID)
		// A release won the order lock after the initial read. Retry the
		// signed success against the new state instead of losing its proof.
		if *r.RetCode == 0 {
			return err
		}
		return nil
	}
	return err
}
