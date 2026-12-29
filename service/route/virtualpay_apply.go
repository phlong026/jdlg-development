package route

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"service/component/virtualpay"
	"service/function"
	"service/model"
	"service/report"
)

// VirtualPayDeps 业务发货所需的依赖集合。
//
// 抽成结构体而非散参数，让 confirm/补偿/推送三处调用点共用相同的注入方式，
// 避免 30+ 参数的函数签名（与 RegisterRoutes 当前局面相比已经很克制）。
type VirtualPayDeps struct {
	UserOrderModel      *model.UserOrderModel
	UserModel           *model.UserRedisModel
	UserDBModel         *model.UserModel
	ReportService       *report.Service
	StoneRecordModel    *model.StoneRecordModel
	MembershipPlanModel *model.MembershipPlanModel
	UserMembershipModel *model.UserMembershipModel
	CertificationModel  *model.CertificationApplicationModel
	XPayMessageLogModel *model.XPayMessageLogModel
	// SessionKeyModel 微信 session_key 缓存：顺路校准（T7）按 openid 取签名凭证
	SessionKeyModel *model.SessionKeyRedisModel
	// WechatCoinCalibrationModel 微信侧代币余额实测记录（D7 双账差额监控）
	WechatCoinCalibrationModel *model.WechatCoinCalibrationModel
	// SupportTicketModel 双账差额自动工单（T7）
	SupportTicketModel *model.SupportTicketModel
	// PricingConfigModel 后台定价配置（充值档位下发/认证道具价格，定价配置化 P1）
	PricingConfigModel *model.PricingConfigModel
	// WechatOrderEvidenceModel 微信实付证据（两方账逐单对平 R1）
	WechatOrderEvidenceModel *model.WechatOrderEvidenceModel
	// Query adapters default to the production WeChat implementations. Tests
	// inject deterministic fakes without replacing package globals.
	GetAccessToken        func(appID, appSecret string) (string, error)
	ReceiveAvatarReview   func(context.Context, []byte) error
	Code2Session          func(context.Context, string, string, string) (*function.WechatCode2SessionResponse, error)
	RefundVirtualPayOrder func(context.Context, string, virtualpay.RefundOrderRequest) (json.RawMessage, error)
	NotifyProvideGoods    func(context.Context, string, virtualpay.NotifyProvideGoodsRequest) error
	QueryVirtualPayOrder  func(context.Context, string, virtualpay.QueryOrderRequest) (*virtualpay.QueryOrderResponse, error)
}

// ErrOrderNotFound 订单不存在。
var ErrOrderNotFound = errors.New("virtualpay: 订单不存在")

// applyVirtualPayOrderSuccess 在订单"已支付确认"后执行业务发货。
//
// 调用约束：
//   - 必须保证幂等：充值使用订单行锁和结算事务，报告使用 ClaimVirtualPayPendingOrder，认证仅允许独立的已核验入口
//   - confirm（阶段 2.2）/ 推送（阶段 3）/ 补偿任务（阶段 2.3）共用此入口
//   - notify_provide_goods 上报由调用方在本函数返回 nil 后异步处理（见 D5）
//
// 状态机：
//   - 已是 success → 直接返回 nil（幂等成功）
//   - recharge 由同一个 MySQL 事务完成余额、流水、会员及 success 终态
//   - 其它业务 pending → claim 成 'delivering' → 走业务发货 → UpdateStatus('success')
//   - claim 失败（status 不是 pending）→ 视为已被其他路径处理；若已 success 返回 nil，否则报错
//
// 处理分支：
//   - recharge 代币模式：加灵石 + 写流水 + 按 amount_fen 匹配会员
//   - certification 道具模式必须走 settleVirtualCertification，避免按订单号直接发货
//
// 返回值：
//   - 已经处于 success 状态时返回 nil（幂等成功）
//   - 非充值业务发货中途失败会回退为 pending，充值失败则由事务整体回滚
func applyVirtualPayOrderSuccess(deps VirtualPayDeps, orderNo string) error {
	if deps.UserOrderModel == nil {
		return errors.New("virtualpay: UserOrderModel 未注入")
	}

	order, err := deps.UserOrderModel.GetByOrderNo(orderNo)
	if err != nil {
		return fmt.Errorf("get order: %w", err)
	}
	if order == nil {
		return ErrOrderNotFound
	}
	if order.Type == "recharge" {
		_, err := model.SettleRechargeOrder(deps.UserOrderModel.DB, model.RechargeSettlementInput{
			OrderNo:     order.OrderNo,
			PayChannel:  "virtualpay",
			AmountFen:   order.AmountFen,
			SceneDesc:   "虚拟支付充值",
			AllowFailed: true,
		}, time.Now())
		return err
	}
	if order.Type == "certification" {
		return errors.New("certification settlement requires verified order evidence")
	}
	if order.Status == "success" {
		return nil
	}

	// 原子锁：仅 RowsAffected=1 的调用方拿到发货资格
	claimed, err := deps.UserOrderModel.ClaimVirtualPayPendingOrder(orderNo)
	if err != nil {
		return fmt.Errorf("claim order: %w", err)
	}
	if !claimed {
		// 重新读一次状态判断是 success（其它路径已发货完）还是别的终态
		order, err = deps.UserOrderModel.GetByOrderNo(orderNo)
		if err != nil {
			return fmt.Errorf("re-get order: %w", err)
		}
		if order != nil && order.Status == "success" {
			return nil
		}
		// status='delivering' 时另一个调用者正在发货，直接返回让其完成
		// status='failed'/'refunded' 时本次已不可发货
		return fmt.Errorf("virtualpay: 订单状态不可发货 status=%q", order.Status)
	}

	switch order.Type {
	case reportPlanType:
		if err := deliverPaidReport(deps, order); err != nil {
			_ = deps.UserOrderModel.ReleasePendingOrder(orderNo)
			return err
		}
	default:
		_ = deps.UserOrderModel.ReleasePendingOrder(orderNo)
		return fmt.Errorf("virtualpay: 不支持的订单 type=%q", order.Type)
	}

	if err := deps.UserOrderModel.UpdateStatus(orderNo, "success"); err != nil {
		if order.Type == reportPlanType {
			// 报告授权以订单号幂等；回退本地中间态后重试可以收敛，
			// 避免订单永久卡在 delivering。
			_ = deps.UserOrderModel.ReleasePendingOrder(orderNo)
		}
		return fmt.Errorf("update order status: %w", err)
	}
	return nil
}

// settleVirtualCertification is called only after fresh provider confirmation.
func settleVirtualCertification(deps VirtualPayDeps, meta *model.VirtualPayOrderMeta, verified bool) error {
	if deps.CertificationModel == nil || deps.UserOrderModel == nil || deps.CertificationModel.DB != deps.UserOrderModel.DB {
		return errors.New("virtualpay: certification store unavailable")
	}
	order, err := deps.UserOrderModel.GetByOrderNo(meta.OrderNo)
	if err != nil {
		return err
	}
	if order.UserID != meta.UserID || order.OpenID != meta.OpenID || order.ProductID != meta.ProductID || order.PayMode != meta.PayMode || (meta.Status == "success" && order.Status != "success") {
		return model.ErrCertificationPaymentMismatch
	}
	if !verified {
		return deps.CertificationModel.CheckRecordedPayment(order, parseAppIDFromDescription(order.Description), meta.AmountFen)
	}
	return deps.CertificationModel.SettlePayment(order, parseAppIDFromDescription(order.Description), "virtualpay", meta.AmountFen)
}

// parseAppIDFromDescription 从 "certification:<id>" 形式的 description 中解析认证工单 ID。
//
// 与 route/certification.go 中 parseCertificationApplicationID 行为一致；
// 没复用是因为本包内私有，避免跨 route 文件耦合带来重构连锁反应。
func parseAppIDFromDescription(desc string) int64 {
	const prefix = "certification:"
	if !strings.HasPrefix(desc, prefix) {
		return 0
	}
	id, err := strconv.ParseInt(desc[len(prefix):], 10, 64)
	if err != nil {
		return 0
	}
	return id
}

// SettleVirtualPayRefundCompleted 退款在微信侧确认完成后的本地收尾（推送与补偿任务共用）。
//
//  1. 核实订单渠道与类型，并整单回收该订单授予的会员（T8 策略：整单回收——首次授予撤销、续期回滚到快照、
//     已被后续订单续期则跳过转人工）。
//  2. 订单落 refunded 终态。
//
// 收尾放在"退款确认完成"而非"发起退款"时点：若退款中途失败回滚（灵石已退还、
// 状态回 success），会员未被回收，无需补偿；反之在确认完成时回收，不会冤枉用户。
func SettleVirtualPayRefundCompleted(deps VirtualPayDeps, orderNo string) error {
	if deps.UserOrderModel == nil {
		return errors.New("virtualpay: UserOrderModel 未注入")
	}
	order, err := deps.UserOrderModel.GetByOrderNo(orderNo)
	if err != nil {
		return err
	}
	// A historical source_order_no can collide with an unrelated receipt.
	// Keep certification and withdrawal out of membership mutation entirely.
	switch order.Type {
	case "certification":
		return model.ErrCertificationPaymentReview
	case "withdraw":
		return model.ErrWithdrawalReview
	}
	if order.OrderNo != orderNo || order.PayChannel != "virtualpay" {
		return errors.New("virtualpay: refund order mismatch")
	}
	// Reclaim the exact entitlement before publishing the refunded terminal
	// state. If this write fails, the verified callback must remain retryable;
	// otherwise an order could say refunded while its membership stays active.
	if deps.UserMembershipModel != nil {
		action, err := deps.UserMembershipModel.RevokeMembershipBySourceOrderNo(orderNo)
		if err != nil {
			log.Printf("[VirtualPay][资金] 退款收尾-会员回收失败，需人工核对: orderNo=%s action=%s err=%v", orderNo, action, err)
			return fmt.Errorf("revoke refund membership: %w", err)
		}
		log.Printf("[VirtualPay][资金] 退款收尾-会员回收: orderNo=%s action=%s", orderNo, action)
	}
	if err := deps.UserOrderModel.UpdateStatus(orderNo, "refunded"); err != nil {
		return err
	}
	return nil
}
