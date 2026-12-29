package route

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"sync"
	"time"

	"service/component/virtualpay"
	"service/config"
	"service/function"
	"service/model"
)

// 补偿任务调参（按 TODO 阶段 2.3 约定，避免散落到 ENV）。
//
// 这些常量值用代码硬编码而非配置项，是因为：
//   - 它们与"前端 success 时序 + 微信 30 分钟未支付自动关闭"绑死，运营改它没意义
//   - 改这些值通常意味着对状态机有新的认识，应当走代码评审而非 env 调参
const (
	virtualpayCompensatePollInterval     = 60 * time.Second
	virtualpayCompensateStaleMinutes     = 2
	virtualpayCompensateExpireMinutes    = 30
	virtualpayCompensateBatchLimit       = 50
	virtualpayGoodsReportRetryBatchLimit = 50
	// refundRefundingStaleMinutes 退款单卡在 refunding 超过该时长即触发微信侧核对。
	// 正常流转（claim → 微信退款 → 推送 refunded）在分钟级完成，10 分钟仍卡住
	// 基本可判定推送丢失或退款中途崩溃。
	refundRefundingStaleMinutes = 10
)

// VirtualPayCompensator 周期性扫描卡 pending 的虚拟支付订单，主动复用 confirm 链路推进发货。
//
// 设计取舍：
//   - 不依赖外部调度（如 cron 容器），让补偿任务随服务进程一起启动/关闭，简化部署
//   - 不并发处理同一批订单，按时间正序串行处理，便于排查
//   - 仅在 cfg.VirtualPay.Enabled=true 时启动，关闭虚拟支付总开关即停用补偿
type VirtualPayCompensator struct {
	cfg  *config.Config
	deps VirtualPayDeps

	stopOnce sync.Once
	stopCh   chan struct{}
	wg       sync.WaitGroup
}

// NewVirtualPayCompensator 创建补偿任务。
//
// 依赖与 confirm 完全一致，便于直接调用 confirmVirtualPayOrder 实现"三路汇聚同一发货函数"。
func NewVirtualPayCompensator(cfg *config.Config, deps VirtualPayDeps) *VirtualPayCompensator {
	return &VirtualPayCompensator{
		cfg:    cfg,
		deps:   deps,
		stopCh: make(chan struct{}),
	}
}

// Start 启动后台 goroutine。重复调用是安全的（仅生效一次）。
//
// 总开关关闭时直接返回，不打日志噪音；启动成功打一行 INFO 便于运维确认。
func (vc *VirtualPayCompensator) Start() {
	if vc == nil || !vc.cfg.VirtualPay.Enabled {
		return
	}
	vc.wg.Add(1)
	go vc.loop()
	log.Println("[VirtualPay] compensator started")
}

// Stop 通知后台 goroutine 退出并等待其返回。
//
// 调用顺序：服务关闭流程中先 Stop 补偿任务，再关闭 DB/Redis，避免在退出过程中触发底层连接错误。
func (vc *VirtualPayCompensator) Stop() {
	if vc == nil {
		return
	}
	vc.stopOnce.Do(func() { close(vc.stopCh) })
	vc.wg.Wait()
}

func (vc *VirtualPayCompensator) loop() {
	defer vc.wg.Done()
	ticker := time.NewTicker(virtualpayCompensatePollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-vc.stopCh:
			return
		case <-ticker.C:
			vc.tick()
		}
	}
}

// tick 一轮补偿处理。
//
// 流程：列出卡住的订单，逐条先查微信状态再推进。绝不能仅按本地年龄批量
// 标 failed，否则微信已支付而本地结算失败的订单会丢失重试机会。
func (vc *VirtualPayCompensator) tick() {
	orderNos, err := vc.deps.UserOrderModel.ListVirtualPayPendingForCompensation(
		virtualpayCompensateStaleMinutes, virtualpayCompensateBatchLimit,
	)
	if err != nil {
		log.Printf("[VirtualPay] list pending err: %v", err)
		return
	}
	if len(orderNos) == 0 {
		vc.scanRefundingStuckOrders()
		vc.retryGoodsDeliverReports()
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, orderNo := range orderNos {
		select {
		case <-vc.stopCh:
			return
		default:
		}
		meta, err := vc.deps.UserOrderModel.GetVirtualPayOrderMeta(orderNo)
		if err != nil || meta == nil {
			log.Printf("[VirtualPay] compensate get meta err: orderNo=%s err=%v", orderNo, err)
			continue
		}
		// 补偿使用下单时记录的环境，可恢复的代币充值使用已验签的通知。
		state, err := advanceVirtualPayOrder(ctx, vc.cfg, vc.deps, meta, "")
		if err != nil {
			log.Printf("[VirtualPay] compensate err: orderNo=%s state=%s err=%v", orderNo, state, err)
			continue
		}
		// 顺路校准（T7）：补偿推进到 PAID 时 session_key 往往仍在 25 分钟窗口内，尽力实测一次
		if state == string(virtualpay.OrderStatePaid) {
			calibrateWechatCoinAfterPaid(ctx, vc.cfg, vc.deps, meta, orderNo)
		}
		log.Printf("[VirtualPay] compensate ok: orderNo=%s state=%s", orderNo, state)
	}
	vc.scanRefundingStuckOrders()
	vc.retryGoodsDeliverReports()
}

// verifyRefundingOrderAgainstWechat 核对一笔卡在 refunding 的订单在微信侧的真实状态。
//
// 供补偿任务与管理端"核对微信侧"按钮（T6）共用。query_order 查询的是原
// 支付订单，不携带本地发起的退款号和退款结果；即使显示退款相关状态，也只能
// 作为审计证据展示，不能据此回收会员。最终收尾只接受已验签且退款号匹配的
// xpay_refund_notify。其它状态同样不自动回滚，原样返回供人工核对。
func verifyRefundingOrderAgainstWechat(ctx context.Context, cfg *config.Config, deps VirtualPayDeps, orderNo string) (virtualpay.OrderState, error) {
	meta, err := deps.UserOrderModel.GetVirtualPayOrderMeta(orderNo)
	if err != nil {
		return "", err
	}
	if meta.Type == "certification" {
		return "", model.ErrCertificationPaymentReview
	}
	if meta.Type == "withdraw" {
		return "", model.ErrWithdrawalReview
	}
	if meta.OpenID == "" {
		return "", errors.New("订单缺少 openid，无法核对微信侧状态")
	}
	if meta.Type == "recharge" && (meta.SettlementVersion == model.RechargeSettlementVersionManualReview || (meta.XPayEnv != nil && !validXPayEnv(meta.XPayEnv))) {
		return "", model.ErrRechargeSettlementRequiresReview
	}
	env := orderXPayEnv(cfg, meta, "")
	if meta.Type == "recharge" && meta.PayMode == "short_series_coin" {
		order, err := deps.UserOrderModel.GetByOrderNo(orderNo)
		if err != nil {
			return "", err
		}
		attempt, err := deps.UserOrderModel.GetVirtualPayRefundAttempt(ctx, order.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", errors.New("历史代币订单退款请核对微信退款推送或原始渠道凭证")
		}
		if err != nil {
			return "", err
		}
		req, err := storedRefundRequest(attempt)
		if err != nil || req.OpenID != meta.OpenID || req.OrderID != meta.OrderNo || meta.XPayEnv != nil && *meta.XPayEnv != req.Env {
			return "", errors.New("退款凭据与原单不一致，请人工核对")
		}
		env = req.Env
	} else if meta.Type == "recharge" && !validXPayEnv(meta.XPayEnv) {
		return "", model.ErrRechargeSettlementRequiresReview
	}
	getAccessToken := deps.GetAccessToken
	if getAccessToken == nil {
		getAccessToken = function.GetAccessToken
	}
	getToken := deps.GetAccessToken
	if getToken == nil {
		getToken = func(appID, secret string) (string, error) { return function.GetAccessTokenContext(ctx, appID, secret) }
	}
	accessToken, err := getToken(cfg.Wechat.AppID, cfg.Wechat.AppSecret)
	if err != nil {
		return "", err
	}
	query := deps.QueryVirtualPayOrder
	if query == nil {
		query = virtualpay.QueryOrder
	}
	resp, err := query(ctx, accessToken, virtualpay.QueryOrderRequest{
		OpenID:     meta.OpenID,
		OutTradeNo: orderNo,
		Env:        env,
	})
	if err != nil {
		return "", err
	}
	if resp == nil {
		return "", errors.New("微信原支付订单核对未返回证据")
	}
	// 顺路补证据（R2）：退款核对回包更新 refund_fee/left_fee（COALESCE 合并不冲旧值）
	captureWechatOrderEvidence(deps, meta, orderNo, resp)
	if resp.State == virtualpay.OrderStateRefund || resp.State == virtualpay.OrderStateRefundRecorded || resp.State == virtualpay.OrderStateUserRefunded {
		log.Printf("[VirtualPay][资金] 原支付单显示退款相关状态，仅记录证据不自动回收权益: orderNo=%s state=%s", orderNo, resp.State)
	}
	return resp.State, nil
}

// scanRefundingStuckOrders 兜底核对卡在 refunding 的退款单（P1-8）。
//
// 正常流转由经退款号核验的 xpay_refund_notify 推送把订单推进到 refunded；
// 推送丢失或进程中途崩溃时保持 refunding 并展示原支付单状态，由运营结合原始
// 退款回执人工核对，不能用原支付单查询结果自动收回权益。
func (vc *VirtualPayCompensator) scanRefundingStuckOrders() {
	orderNos, err := vc.deps.UserOrderModel.ListVirtualPayRefundingStale(refundRefundingStaleMinutes, virtualpayCompensateBatchLimit)
	if err != nil {
		log.Printf("[VirtualPay] list refunding-stale err: %v", err)
		return
	}
	if len(orderNos) == 0 {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, orderNo := range orderNos {
		select {
		case <-vc.stopCh:
			return
		default:
		}
		state, err := verifyRefundingOrderAgainstWechat(ctx, vc.cfg, vc.deps, orderNo)
		if err != nil {
			log.Printf("[VirtualPay][资金] refunding-stale 核对失败，需人工处理: orderNo=%s err=%v", orderNo, err)
			continue
		}
		log.Printf("[VirtualPay][资金] refunding-stale 原支付状态=%s，退款须按退款号和回执人工核对: orderNo=%s", state, orderNo)
	}
}

func (vc *VirtualPayCompensator) retryGoodsDeliverReports() {
	items, err := vc.deps.UserOrderModel.ListVirtualPayGoodsDeliverReportPending(virtualpayGoodsReportRetryBatchLimit)
	if err != nil {
		log.Printf("[VirtualPay] list deliver report pending err: %v", err)
		return
	}
	if len(items) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, meta := range items {
		select {
		case <-vc.stopCh:
			return
		default:
		}
		if err := reportVirtualPayGoodsDelivered(ctx, vc.cfg, vc.deps, meta, ""); err != nil {
			log.Printf("[VirtualPay] retry deliver report err: orderNo=%s err=%v", meta.OrderNo, err)
			continue
		}
		log.Printf("[VirtualPay] retry deliver report ok: orderNo=%s", meta.OrderNo)
	}
}
