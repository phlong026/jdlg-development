package route

import (
	"errors"
	"fmt"
	"log"
	"strconv"

	"service/component/virtualpay"
	"service/model"
)

var errVirtualPayAmountMismatch = errors.New("virtualpay paid amount evidence mismatch")

// 微信订单实付证据（两方账拉通 R2）。
//
// 挂钩点：advanceVirtualPayOrder 与 verifyRefundingOrderAgainstWechat 里
// 本来就会调 /xpay/query_order，把回包顺手存证并比对——零额外微信调用。
// 旁路设计：存证/比对失败只留日志，绝不影响支付与退款主链路。

// captureWechatOrderEvidence 存证 + 实付比对。
//
//   - 回包解析容错（两种结构），金额字段认不出时比对记 unknown，仅存原文
//   - state=PAID 且实付 != 应付 → 自动生成 [资金] pay_diff 工单（每单一张）
//   - 退款路径（REFUND）只补证据不生成 pay_diff 工单（付款时的比对机会已过）
func captureWechatOrderEvidence(deps VirtualPayDeps, meta *model.VirtualPayOrderMeta, orderNo string, resp *virtualpay.QueryOrderResponse) {
	if deps.WechatOrderEvidenceModel == nil || resp == nil || len(resp.Raw) == 0 {
		return
	}
	ev, err := model.ParseWechatOrderEvidence(resp.Raw)
	if err != nil {
		log.Printf("[VirtualPay][资金] 订单证据解析失败（原文已留推送日志）: orderNo=%s err=%v", orderNo, err)
		return
	}
	ev.OrderNo = orderNo
	ev.WechatState = string(resp.State)
	ev.AmountMatch = model.ComparePaidAmount(meta.AmountFen, ev)
	if err := deps.WechatOrderEvidenceModel.Upsert(ev); err != nil {
		log.Printf("[VirtualPay][资金] 订单证据保存失败: orderNo=%s err=%v", orderNo, err)
		return
	}
	if ev.AmountMatch == model.AmountMatchMismatch {
		log.Printf("[VirtualPay][资金] 订单金额证据不一致: orderNo=%s 应付=%d 微信订单=%s 微信实付=%s", orderNo, meta.AmountFen, evidenceNumber(ev.OrderFeeFen), evidenceNumber(ev.PaidFeeFen))
		createPayDiffTicket(deps, meta, ev)
	}
}

// validateVirtualPayPaidAmount gates recharge fulfillment on the provider's
// monetary evidence. Missing money fields are "unknown" and remain usable only
// for newly source-marked orders; any explicit contradiction is persisted as
// manual review so a later push cannot bypass it.
func validateVirtualPayPaidAmount(deps VirtualPayDeps, meta *model.VirtualPayOrderMeta, resp *virtualpay.QueryOrderResponse) error {
	if meta == nil || meta.Type != "recharge" || resp == nil || resp.State != virtualpay.OrderStatePaid {
		return nil
	}
	if len(resp.Raw) == 0 {
		return nil // SettleRechargeOrder still verifies the settlement source.
	}
	ev, err := model.ParseWechatOrderEvidence(resp.Raw)
	if err != nil {
		_, markErr := deps.UserOrderModel.MarkRechargeSettlementReview(meta.OrderNo)
		if markErr != nil {
			return fmt.Errorf("parse paid amount evidence: %v; mark review: %w", err, markErr)
		}
		return fmt.Errorf("parse paid amount evidence: %w", err)
	}
	if model.ComparePaidAmount(meta.AmountFen, ev) != model.AmountMatchMismatch {
		return nil
	}
	if _, markErr := deps.UserOrderModel.MarkRechargeSettlementReview(meta.OrderNo); markErr != nil {
		return fmt.Errorf("%w; mark review: %v", errVirtualPayAmountMismatch, markErr)
	}
	return fmt.Errorf("%w: expected_fen=%d order_fee=%s paid_fee=%s coupon_fee=%s order_type=%s",
		errVirtualPayAmountMismatch, meta.AmountFen, evidenceNumber(ev.OrderFeeFen), evidenceNumber(ev.PaidFeeFen), evidenceNumber(ev.CouponFeeFen), evidenceNumber(ev.OrderType))
}

func evidenceNumber(value *int64) string {
	if value == nil {
		return "未返回"
	}
	return strconv.FormatInt(*value, 10)
}

// createPayDiffTicket 实付与应付不一致的核对工单（每单一张未关闭）。
func createPayDiffTicket(deps VirtualPayDeps, meta *model.VirtualPayOrderMeta, ev *model.WechatOrderEvidence) {
	if deps.SupportTicketModel == nil || deps.SupportTicketModel.DB == nil {
		return
	}
	if existingID, err := deps.SupportTicketModel.GetLatestOpenTicketIDBySource("pay_diff", ev.OrderNo); err == nil {
		log.Printf("[VirtualPay][资金] 订单已有未关闭实付差异工单 #%d: orderNo=%s", existingID, ev.OrderNo)
		return
	}
	var diff *int64
	if ev.PaidFeeFen != nil {
		difference := *ev.PaidFeeFen - meta.AmountFen
		diff = &difference
	}
	if _, err := deps.SupportTicketModel.Create(&model.SupportTicketCreateInput{
		UserID:     meta.UserID,
		Type:       "pay_diff",
		SourceType: "pay_diff",
		SourceID:   ev.OrderNo,
		Title:      "支付金额证据不一致：" + ev.OrderNo,
		Content: fmt.Sprintf("我方应付 %d 分。微信订单金额（分）%s，实付（分）%s，优惠（分）%s，订单类型 %s。请按微信原始订单回执核对。", meta.AmountFen,
			evidenceNumber(ev.OrderFeeFen), evidenceNumber(ev.PaidFeeFen), evidenceNumber(ev.CouponFeeFen), evidenceNumber(ev.OrderType)),
		Priority:  "high",
		CreatedBy: "system:pay_evidence",
		SourcePayload: map[string]interface{}{
			"order_no":       ev.OrderNo,
			"user_id":        meta.UserID,
			"expected_fen":   meta.AmountFen,
			"paid_fee_fen":   ev.PaidFeeFen,
			"order_fee_fen":  ev.OrderFeeFen,
			"coupon_fee_fen": ev.CouponFeeFen,
			"order_type":     ev.OrderType,
			"diff_fen":       diff,
			"wxpay_order_id": ev.WxpayOrderID,
			"wechat_state":   ev.WechatState,
		},
	}); err != nil {
		log.Printf("[VirtualPay][资金] 实付差异工单创建失败，需人工关注: orderNo=%s err=%v", ev.OrderNo, err)
		return
	}
	log.Printf("[VirtualPay][资金] 实付差异工单已创建: orderNo=%s diff=%s", ev.OrderNo, evidenceNumber(diff))
}
