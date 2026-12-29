package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

// UserOrder 用户订单（充值/消费/文创/提现）
// type: recharge-充值, consume-消费, culture-文创, withdraw-提现
// amount: 充值为正，消费/文创/提现为负（单位：灵石或元，与业务一致）
type UserOrder struct {
	XPayEnv               *int       `json:"xpay_env,omitempty" db:"xpay_env"`
	SettlementVersion     int        `json:"settlement_version" db:"settlement_version"`
	ID                    int64      `json:"id" db:"id"`
	UserID                int64      `json:"user_id" db:"user_id"`
	DesignerUserID        int64      `json:"designer_user_id" db:"designer_user_id"`
	TemplateID            *int64     `json:"template_id,omitempty" db:"template_id"`
	OrderNo               string     `json:"order_no" db:"order_no"`
	Type                  string     `json:"type" db:"type"` // recharge, consume, culture, withdraw
	OrderCategory         string     `json:"order_category" db:"order_category"`
	Amount                int64      `json:"amount" db:"amount"` // 正数充值，负数消费/文创/提现
	Status                string     `json:"status" db:"status"` // success, pending, failed
	ReviewStatus          string     `json:"review_status" db:"review_status"`
	Title                 string     `json:"title" db:"title"`
	Description           string     `json:"description" db:"description"`
	PayChannel            string     `json:"pay_channel" db:"pay_channel"`
	PayMode               string     `json:"pay_mode" db:"pay_mode"`
	ProductID             string     `json:"product_id" db:"product_id"`
	AmountFen             int64      `json:"amount_fen" db:"amount_fen"`
	DeliverReported       bool       `json:"deliver_reported" db:"deliver_reported"`
	DeliverReportAttempts int        `json:"deliver_report_attempts" db:"deliver_report_attempts"`
	OpenID                string     `json:"openid,omitempty" db:"openid"`
	CompletedAt           *time.Time `json:"completed_at,omitempty" db:"completed_at"`
	CreatedAt             time.Time  `json:"created_at" db:"created_at"`
}

// AmountInStones normalizes the order for display. Certification is a cash
// payment and gets an equivalent at the platform's configured conversion rate.
func (o UserOrder) AmountInStones(coinRatio int64) float64 {
	if o.Type == "certification" || o.OrderCategory == "certification" {
		if o.AmountFen > 0 {
			return float64(o.AmountFen) * float64(coinRatio) / 100
		}
		return float64(o.Amount) * float64(coinRatio)
	}
	return float64(o.Amount)
}

type OrderManagementItem struct {
	SettlementVersion     int    `json:"settlement_version"`
	ID                    int64  `json:"id"`
	UserID                int64  `json:"user_id"`
	Username              string `json:"username"`
	Nickname              string `json:"nickname"`
	DesignerUserID        int64  `json:"designer_user_id"`
	TemplateID            *int64 `json:"template_id,omitempty"`
	OrderNo               string `json:"order_no"`
	Type                  string `json:"type"`
	OrderCategory         string `json:"order_category"`
	Amount                int64  `json:"amount"`
	Status                string `json:"status"`
	ReviewStatus          string `json:"review_status"`
	Title                 string `json:"title"`
	Description           string `json:"description"`
	PayChannel            string `json:"pay_channel"`
	PayMode               string `json:"pay_mode"`
	ProductID             string `json:"product_id"`
	AmountFen             int64  `json:"amount_fen"`
	DeliverReported       bool   `json:"deliver_reported"`
	DeliverReportAttempts int    `json:"deliver_report_attempts"`
	// WechatCoinMirror 该订单用户的"微信侧代币在账"本地镜像（见 WechatCoinMirrorByUsers）。
	// 仅列表接口按页批量填充；道具模式/消费类订单该值属于用户维度而非订单维度，前端需按列语义展示。
	WechatCoinMirror int64 `json:"wechat_coin_mirror"`
	// 微信侧实付证据（两方账拉通 R3）：列表 LEFT JOIN wechat_order_evidence 填充，
	// 无证据（旧通道/未核对）为 nil/"unknown"。
	WechatPaidFen  *int64     `json:"wechat_paid_fen"`
	WechatPayMatch string     `json:"wechat_pay_match"`
	WxpayOrderID   string     `json:"wxpay_order_id"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

type OrderManagementSummary struct {
	TotalCount    int64 `json:"total_count"`
	SuccessAmount int64 `json:"success_amount"`
	SuccessCount  int64 `json:"success_count"`
	PendingCount  int64 `json:"pending_count"`
}

// UserOrderModel 用户订单数据访问层
type UserOrderModel struct {
	DB *sql.DB
}

type userOrderExecutor interface {
	Exec(query string, args ...interface{}) (sql.Result, error)
}

// NewUserOrderModel 创建模型
func NewUserOrderModel(db *sql.DB) *UserOrderModel {
	return &UserOrderModel{DB: db}
}

// InitTable 初始化表
func (m *UserOrderModel) InitTable() error {
	schema := `
CREATE TABLE IF NOT EXISTS user_orders (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  user_id BIGINT UNSIGNED NOT NULL COMMENT '用户ID',
  designer_user_id BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '设计师用户ID',
	  template_id BIGINT UNSIGNED NULL DEFAULT NULL COMMENT '关联模板ID',
  order_no VARCHAR(64) NOT NULL COMMENT '订单号',
  type VARCHAR(32) NOT NULL COMMENT '类型: recharge/consume/culture/withdraw',
  order_category VARCHAR(32) NOT NULL DEFAULT '' COMMENT '订单分类: template/service/recharge/ai/withdraw/certification',
  amount BIGINT NOT NULL DEFAULT 0 COMMENT '金额：充值为正，消费/文创/提现为负',
  status VARCHAR(32) NOT NULL DEFAULT 'success' COMMENT '状态: success/pending/failed',
  review_status VARCHAR(32) NOT NULL DEFAULT 'not_applicable' COMMENT '评价状态: not_applicable/pending_review/reviewed',
  title VARCHAR(255) DEFAULT '' COMMENT '标题',
  description VARCHAR(512) DEFAULT '' COMMENT '描述',
  completed_at DATETIME NULL DEFAULT NULL COMMENT '订单完成时间',
  user_deleted TINYINT(1) NOT NULL DEFAULT 0,
  user_deleted_at DATETIME NULL DEFAULT NULL,
	settlement_version TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '充值结算证据版本',
	xpay_env TINYINT UNSIGNED NULL DEFAULT NULL COMMENT '虚拟支付环境: 0正式/1沙箱，NULL为历史未知',
	xpay_refund_id VARCHAR(64) NULL DEFAULT NULL COMMENT '商户发起虚拟支付退款号',
	xpay_refund_wx_id VARCHAR(128) NULL DEFAULT NULL COMMENT '微信虚拟支付退款号',
  created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
  UNIQUE KEY uk_order_no (order_no),
  KEY idx_user_created (user_id, created_at),
  KEY idx_user_type (user_id, type),
	  KEY idx_user_deleted_created (user_id, user_deleted, created_at),
	  KEY idx_template_id (template_id),
  KEY idx_designer_user (designer_user_id),
  KEY idx_user_review_status (user_id, review_status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='用户订单(充值/消费/文创/提现)';
`
	_, err := m.DB.Exec(schema)
	if err != nil {
		return err
	}
	// 历史订单缺少最后变更时间，从迁移时开始等待完整的退款核对窗口。
	if _, alterErr := m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP`); alterErr != nil && !isMySQLDuplicateColumn(alterErr) {
		return fmt.Errorf("add user_orders.updated_at: %w", alterErr)
	}
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN designer_user_id BIGINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '设计师用户ID'`)
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN template_id BIGINT UNSIGNED NULL DEFAULT NULL COMMENT '关联模板ID'`)
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN order_category VARCHAR(32) NOT NULL DEFAULT '' COMMENT '订单分类: template/service/recharge/ai/withdraw/certification'`)
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN review_status VARCHAR(32) NOT NULL DEFAULT 'not_applicable' COMMENT '评价状态: not_applicable/pending_review/reviewed'`)
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN completed_at DATETIME NULL DEFAULT NULL COMMENT '订单完成时间'`)
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN user_deleted TINYINT(1) NOT NULL DEFAULT 0`)
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN user_deleted_at DATETIME NULL DEFAULT NULL`)
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD INDEX idx_user_deleted_created (user_id, user_deleted, created_at)`)
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD INDEX idx_template_id (template_id)`)
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD INDEX idx_designer_user (designer_user_id)`)
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD INDEX idx_user_review_status (user_id, review_status)`)

	// 虚拟支付迁移（详见 docs/虚拟支付迁移TODO.md 阶段 1.3）
	// product_id：道具单填 productId（cert_designer / cert_enterprise），代币单为空
	// pay_channel：支付通道，wechatpay（旧 JSAPI）/ virtualpay（新虚拟支付）
	// pay_mode：虚拟支付下单模式，short_series_goods（道具）/ short_series_coin（代币）
	// xpay_attach：透传业务参数，便于追溯
	// xpay_env：下单时冻结的微信虚拟支付环境，0=正式、1=沙箱；历史订单为 NULL
	// amount_fen：原始充值/支付金额（分）。代币单 amount 存的是灵石数，会员匹配/对账需要原始分数
	// deliver_reported / deliver_report_attempts：道具模式 notify_provide_goods 上报状态与重试次数（D5）
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN product_id VARCHAR(64) NULL DEFAULT NULL COMMENT '虚拟支付道具ID'`)
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN pay_channel VARCHAR(16) NOT NULL DEFAULT 'wechatpay' COMMENT '支付通道: wechatpay/virtualpay'`)
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN pay_mode VARCHAR(32) NULL DEFAULT NULL COMMENT '虚拟支付下单模式: short_series_goods/short_series_coin'`)
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN xpay_attach VARCHAR(128) NULL DEFAULT NULL COMMENT '虚拟支付业务透传'`)
	if _, alterErr := m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN xpay_env TINYINT UNSIGNED NULL DEFAULT NULL COMMENT '虚拟支付环境: 0正式/1沙箱，NULL为历史未知'`); alterErr != nil && !isMySQLDuplicateColumn(alterErr) {
		return fmt.Errorf("add user_orders.xpay_env: %w", alterErr)
	}
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN amount_fen BIGINT NULL DEFAULT NULL COMMENT '原始支付金额(分)，代币单会员匹配与对账使用'`)
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN deliver_reported TINYINT(1) NOT NULL DEFAULT 0 COMMENT '道具模式是否已成功上报 notify_provide_goods'`)
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN deliver_report_attempts INT NOT NULL DEFAULT 0 COMMENT 'notify_provide_goods 上报重试次数'`)
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN openid VARCHAR(64) NULL DEFAULT NULL COMMENT '虚拟支付用户 openid，confirm/补偿/推送分发使用'`)
	if _, alterErr := m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN settlement_version TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '充值结算证据版本'`); alterErr != nil && !isMySQLDuplicateColumn(alterErr) {
		return fmt.Errorf("add user_orders.settlement_version: %w", alterErr)
	}
	if _, alterErr := m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN xpay_refund_id VARCHAR(64) NULL DEFAULT NULL COMMENT '商户发起虚拟支付退款号'`); alterErr != nil && !isMySQLDuplicateColumn(alterErr) {
		return fmt.Errorf("add user_orders.xpay_refund_id: %w", alterErr)
	}
	if _, alterErr := m.DB.Exec(`ALTER TABLE user_orders ADD COLUMN xpay_refund_wx_id VARCHAR(128) NULL DEFAULT NULL COMMENT '微信虚拟支付退款号'`); alterErr != nil && !isMySQLDuplicateColumn(alterErr) {
		return fmt.Errorf("add user_orders.xpay_refund_wx_id: %w", alterErr)
	}
	_, _ = m.DB.Exec(`ALTER TABLE user_orders ADD INDEX idx_pay_channel_status (pay_channel, status)`)
	return m.InitVirtualPayRefundAttemptTable()
}

// Create 插入一条订单
func (m *UserOrderModel) Create(userID int64, orderNo, typ string, amount int64, status, title, description string) error {
	return m.CreateDetailed(&UserOrder{
		UserID:         userID,
		DesignerUserID: 0,
		TemplateID:     nil,
		OrderNo:        orderNo,
		Type:           typ,
		OrderCategory:  typ,
		Amount:         amount,
		Status:         status,
		ReviewStatus:   "not_applicable",
		Title:          title,
		Description:    description,
	})
}

func (m *UserOrderModel) CreateWithTx(tx *sql.Tx, userID int64, orderNo, typ string, amount int64, status, title, description string) error {
	return m.CreateDetailedWithTx(tx, &UserOrder{
		UserID:         userID,
		DesignerUserID: 0,
		TemplateID:     nil,
		OrderNo:        orderNo,
		Type:           typ,
		OrderCategory:  typ,
		Amount:         amount,
		Status:         status,
		ReviewStatus:   "not_applicable",
		Title:          title,
		Description:    description,
	})
}

func (m *UserOrderModel) CreateDetailed(order *UserOrder) error {
	return m.createDetailedWithExecutor(m.DB, order)
}

func (m *UserOrderModel) CreateDetailedWithTx(tx *sql.Tx, order *UserOrder) error {
	return m.createDetailedWithExecutor(tx, order)
}

func (m *UserOrderModel) createDetailedWithExecutor(executor userOrderExecutor, order *UserOrder) error {
	query := `INSERT INTO user_orders (user_id, designer_user_id, template_id, order_no, type, order_category, amount, status, review_status, title, description, amount_fen, settlement_version, completed_at, created_at)
	          VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NOW())`
	var completedAt interface{}
	var templateID interface{}
	var amountFen interface{}
	settlementVersion := RechargeSettlementVersionUnknown
	if order.CompletedAt != nil {
		completedAt = *order.CompletedAt
	} else if order.Status == "success" {
		completedAt = time.Now()
	}
	if order.TemplateID != nil && *order.TemplateID > 0 {
		templateID = *order.TemplateID
	}
	if order.AmountFen > 0 {
		amountFen = order.AmountFen
	}
	if order.Type == "recharge" && order.Status == "pending" && order.AmountFen > 0 {
		settlementVersion = RechargeSettlementVersionAtomicEligible
	}
	_, err := executor.Exec(query, order.UserID, order.DesignerUserID, templateID, order.OrderNo, order.Type, order.OrderCategory, order.Amount, order.Status, order.ReviewStatus, order.Title, order.Description, amountFen, settlementVersion, completedAt)
	return err
}

// VirtualPayOrderInput 虚拟支付下单时需写入 user_orders 的全部字段。
//
// 与旧 JSAPI 通路并存：旧通路仍走 CreateDetailed，pay_channel 默认 'wechatpay'；
// 新通路通过本方法创建，显式落 pay_channel/pay_mode/product_id/amount_fen 等字段。
type VirtualPayOrderInput struct {
	ExpectedOrderNo string // 已向用户展示的认证订单；禁止把旧页面的确认应用到另一单
	UserID          int64
	OpenID          string // 微信用户 openid，confirm/推送/补偿/退款分发都依赖
	OrderNo         string
	Type            string // recharge / certification
	OrderCategory   string // recharge / enterprise_recharge / certification
	Amount          int64  // 充值订单为灵石数；认证费订单为 0（金额走 amount_fen）
	AmountFen       int64  // 原始支付金额（分）；会员匹配/对账使用
	Title           string
	Description     string
	PayMode         string // short_series_coin / short_series_goods
	ProductID       string // 道具单填 productId；代币单为空
	XPayAttach      string
	XPayEnv         *int // 0=正式，1=沙箱；nil 仅用于历史兼容
}

// CreateVirtualPayOrder 写入一条 pay_channel='virtualpay' 的待支付订单。
//
// 与 CreateDetailed 分离，是为了让"哪些字段是虚拟支付特有的"显式可见，避免在 createDetailedWithExecutor
// 里强行兼容两套语义。订单创建后，前端拿到 order_no 与 signData，调用 wx.requestVirtualPayment 拉起支付。
func (m *UserOrderModel) CreateVirtualPayOrder(in *VirtualPayOrderInput) error {
	if in.Type == "certification" {
		return NewCertificationApplicationModel(m.DB).reserveVirtualOrder(in)
	}
	return insertVirtualPayOrder(m.DB, in)
}

func insertVirtualPayOrder(exec userOrderExecutor, in *VirtualPayOrderInput) error {
	query := `INSERT INTO user_orders
		(user_id, order_no, type, order_category, amount, status, review_status, title, description,
		 pay_channel, pay_mode, product_id, amount_fen, xpay_attach, xpay_env, openid, settlement_version, created_at)
		VALUES (?, ?, ?, ?, ?, 'pending', 'not_applicable', ?, ?, 'virtualpay', ?, ?, ?, ?, ?, ?, ?, NOW())`
	var productID, attach, xpayEnv, openid interface{}
	if in.ProductID != "" {
		productID = in.ProductID
	}
	if in.XPayAttach != "" {
		attach = in.XPayAttach
	}
	if in.XPayEnv != nil {
		xpayEnv = *in.XPayEnv
	}
	if in.OpenID != "" {
		openid = in.OpenID
	}
	settlementVersion := RechargeSettlementVersionUnknown
	if in.Type == "certification" && in.OpenID == "" && in.XPayEnv == nil {
		settlementVersion = certificationQuoteReserved
	}
	if in.Type == "recharge" && in.AmountFen > 0 {
		settlementVersion = RechargeSettlementVersionAtomicEligible
	}
	_, err := exec.Exec(query,
		in.UserID, in.OrderNo, in.Type, in.OrderCategory, in.Amount, in.Title, in.Description,
		in.PayMode, productID, in.AmountFen, attach, xpayEnv, openid, settlementVersion,
	)
	return err
}

// VirtualPayOrderMeta 给 confirm/补偿/推送分发用的最小订单元信息。
//
// 不直接复用 UserOrder：UserOrder 不含 openid/pay_mode/amount_fen 等虚拟支付特有字段。
type VirtualPayOrderMeta struct {
	OrderNo           string
	UserID            int64
	OpenID            string
	Status            string
	Type              string
	Amount            int64
	PayMode           string
	ProductID         string
	AmountFen         int64
	XPayEnv           *int
	SettlementVersion int
}

// GetVirtualPayOrderMeta 读取虚拟支付订单元信息。
//
// confirm 接口在调用 /xpay/query_order 前必须先取 openid + status，
// 这条专属 SELECT 比走 GetByOrderNo + 单独查 amount_fen/openid 更直接。
func (m *UserOrderModel) GetVirtualPayOrderMeta(orderNo string) (*VirtualPayOrderMeta, error) {
	row := m.DB.QueryRow(
		`SELECT user_id, COALESCE(openid, ''), status, type, amount, COALESCE(pay_mode, ''), COALESCE(product_id, ''), COALESCE(amount_fen, 0), xpay_env, COALESCE(settlement_version, 0)
		 FROM user_orders WHERE order_no = ? AND pay_channel = 'virtualpay'`, orderNo)
	meta := &VirtualPayOrderMeta{OrderNo: orderNo}
	var xpayEnv sql.NullInt64
	if err := row.Scan(&meta.UserID, &meta.OpenID, &meta.Status, &meta.Type, &meta.Amount, &meta.PayMode, &meta.ProductID, &meta.AmountFen, &xpayEnv, &meta.SettlementVersion); err != nil {
		return nil, err
	}
	if xpayEnv.Valid {
		env := int(xpayEnv.Int64)
		meta.XPayEnv = &env
	}
	return meta, nil
}

// VirtualPayRefundIdentity is the locally persisted evidence that binds a
// refund callback to the refund request initiated for one order.
type VirtualPayRefundIdentity struct {
	OrderNo     string
	Status      string
	MchRefundID string
	WxRefundID  string
	AmountFen   int64
}

// ClaimVirtualPayRefunding persists the merchant refund ID before the remote
// request. A callback can therefore be authenticated against local intent even
// when the refund_order HTTP response is lost.
func (m *UserOrderModel) ClaimVirtualPayRefunding(orderID int64, mchRefundID string) (bool, error) {
	mchRefundID = strings.TrimSpace(mchRefundID)
	if mchRefundID == "" {
		return false, errors.New("virtualpay refund id is empty")
	}
	result, err := m.DB.Exec(
		`UPDATE user_orders
		 SET status = 'refunding', xpay_refund_id = ?, xpay_refund_wx_id = NULL
		 WHERE id = ? AND pay_channel = 'virtualpay' AND type = 'recharge' AND status = 'success'
 AND settlement_version<>4 AND NOT EXISTS (SELECT 1 FROM virtualpay_refund_attempts WHERE order_id=?)`,
		mchRefundID, orderID, orderID,
	)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (m *UserOrderModel) GetVirtualPayRefundIdentity(orderNo string) (*VirtualPayRefundIdentity, error) {
	identity := &VirtualPayRefundIdentity{OrderNo: orderNo}
	err := m.DB.QueryRow(
		`SELECT status, COALESCE(xpay_refund_id, ''), COALESCE(xpay_refund_wx_id, ''), COALESCE(amount_fen, 0)
		 FROM user_orders WHERE order_no = ? AND pay_channel = 'virtualpay' AND type = 'recharge'`,
		orderNo,
	).Scan(&identity.Status, &identity.MchRefundID, &identity.WxRefundID, &identity.AmountFen)
	if err != nil {
		return nil, err
	}
	return identity, nil
}

// MatchesRefundIDs rejects every conflicting identifier. A legacy row
// may only have one side of the original merchant/provider pair.
func (i *VirtualPayRefundIdentity) MatchesRefundIDs(merchantID, providerID string) bool {
	if i.MchRefundID != "" && merchantID != "" && i.MchRefundID != merchantID || i.WxRefundID != "" && providerID != "" && i.WxRefundID != providerID {
		return false
	}
	return merchantID != "" && merchantID == i.MchRefundID || providerID != "" && providerID == i.WxRefundID
}

// MarkDeliverReported 标记一条订单的微信侧 notify_provide_goods 上报状态。
//
// 道具模式发货后必须向微信上报，本方法用于在上报成功/失败后回写：
//   - success 为 true 时 deliver_reported=1，补偿任务跳过
//   - success 为 false 时仅 deliver_report_attempts++，留给补偿任务下次重试
func (m *UserOrderModel) MarkDeliverReported(orderNo string, success bool) error {
	if success {
		_, err := m.DB.Exec(
			`UPDATE user_orders SET deliver_reported = 1, deliver_report_attempts = deliver_report_attempts + 1
			 WHERE order_no = ?`, orderNo)
		return err
	}
	_, err := m.DB.Exec(
		`UPDATE user_orders SET deliver_report_attempts = deliver_report_attempts + 1 WHERE order_no = ?`,
		orderNo)
	return err
}

// ClaimVirtualPayPendingOrder 尝试把虚拟支付订单从 pending 原子推进到中间状态 'delivering'。
//
// 这是 applyVirtualPayOrderSuccess 用于解决"confirm/推送/补偿三路并发同时发货"问题的关键锁：
//   - 仅 RowsAffected=1 的调用方拿到发货资格，其余调用方会拿到 RowsAffected=0
//   - 拿到资格的调用方在业务发货成功后再调 UpdateStatus(orderNo, 'success') 收尾
//   - 调用方失败时应主动调 ReleasePendingOrder 把状态回退到 pending，避免订单卡死
//
// 设计取舍：用中间态而非直接 pending→success，是为了让"业务发货中途失败"
// 这个真实场景能可靠重试；如果一步到位 success，发货异常时订单状态已变，
// 后续重试时幂等检查会以为已发货过而跳过。
func (m *UserOrderModel) ClaimVirtualPayPendingOrder(orderNo string) (bool, error) {
	res, err := m.DB.Exec(
		`UPDATE user_orders SET status = 'delivering' WHERE order_no = ? AND status = 'pending' AND type NOT IN ('certification','withdraw')`,
		orderNo,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// ReleasePendingOrder 把一条 'delivering' 状态的订单回退到 'pending'，便于重试。
//
// 仅在 ClaimVirtualPayPendingOrder 拿到锁但业务发货失败时使用。
// 不影响已经走到 success/failed/refunded 的订单。
func (m *UserOrderModel) ReleasePendingOrder(orderNo string) error {
	_, err := m.DB.Exec(
		`UPDATE user_orders SET status = 'pending' WHERE order_no = ? AND status = 'delivering' AND type NOT IN ('certification','withdraw')`,
		orderNo,
	)
	return err
}

// ListVirtualPayPendingForCompensation 列出需要补偿任务关注的虚拟支付订单。
//
// 选择标准：pay_channel='virtualpay' AND status IN ('pending','delivering') 且创建超过 staleMinutes 分钟。
// 把 'delivering' 也纳入：避免某次 claim 后业务进程崩溃留下的"半成品"订单永久卡住。
//
// staleMinutes 用于避免和 confirm 接口竞争（用户刚下单的订单还在前端 success 路径上）。
//
// 仅返回最少必要字段，让补偿任务批量处理时减少回包大小。
// ListVirtualPayRefundingStale 列出卡在 refunding 状态超过 staleMinutes 的退款单。
// 正常流程由微信 xpay_refund_notify 推送推进到 refunded；推送丢失或进程在
// 退款中途崩溃时订单会永久卡死，由补偿任务用微信侧订单状态兜底核对。
func (m *UserOrderModel) ListVirtualPayRefundingStale(staleMinutes, limit int) ([]string, error) {
	rows, err := m.DB.Query(
		`SELECT order_no FROM user_orders
		 WHERE pay_channel = 'virtualpay' AND type = 'recharge' AND status = 'refunding'
		   AND updated_at < (NOW() - INTERVAL ? MINUTE)
		 ORDER BY updated_at ASC LIMIT ?`,
		staleMinutes, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var orderNos []string
	for rows.Next() {
		var no string
		if err := rows.Scan(&no); err != nil {
			return nil, err
		}
		orderNos = append(orderNos, no)
	}
	return orderNos, rows.Err()
}

func (m *UserOrderModel) ListVirtualPayPendingForCompensation(staleMinutes, limit int) ([]string, error) {
	rows, err := m.DB.Query(
		`SELECT order_no FROM user_orders
		 WHERE pay_channel = 'virtualpay'
           AND NOT (type='certification' AND status='pending' AND COALESCE(settlement_version,0)=?)
		   AND ((status = 'pending' AND (type <> 'recharge' OR COALESCE(settlement_version, 0) IN (0, 5)))
		        OR (type = 'recharge' AND status = 'failed' AND COALESCE(settlement_version, 0) IN (0, 5))
		        OR (type = 'recharge' AND COALESCE(pay_mode, '') = 'short_series_coin'
		            AND status IN ('pending', 'failed') AND COALESCE(settlement_version, 0) IN (3, 6))
		        OR (type = 'recharge' AND status = 'cancelled' AND pay_mode = 'short_series_coin'
                    AND xpay_env IN (0,1) AND COALESCE(settlement_version,0) IN (0,3,5,6))
		        OR (type = 'recharge' AND status = 'delivering' AND COALESCE(settlement_version, 0) = 0)
		        OR (type <> 'recharge' AND status = 'delivering'))
		   AND (status = 'delivering'
		        OR COALESCE(pay_mode, '') <> 'short_series_coin'
		        OR EXISTS (
		          SELECT 1 FROM xpay_message_logs l
		          WHERE l.out_trade_no = user_orders.order_no
		            AND l.event = 'xpay_coin_pay_notify'
		            AND l.processed = 0
		        ))
		   AND created_at < (NOW() - INTERVAL ? MINUTE)
		 ORDER BY created_at ASC LIMIT ?`,
		certificationQuoteReserved, staleMinutes, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var orderNos []string
	for rows.Next() {
		var no string
		if err := rows.Scan(&no); err != nil {
			return nil, err
		}
		orderNos = append(orderNos, no)
	}
	return orderNos, rows.Err()
}

// MarkVirtualPayUnpaidExpired 仅在微信明确返回 NOTPAY 后，把一笔超时 pending 单
// 原子标记为未支付终态。补偿任务不得在查询渠道之前按年龄批量失败订单。
func (m *UserOrderModel) MarkVirtualPayUnpaidExpired(orderNo string, expireMinutes int) (bool, error) {
	result, err := m.DB.Exec(
		`UPDATE user_orders SET status = 'failed', settlement_version = CASE settlement_version WHEN 5 THEN 6 ELSE 3 END
		 WHERE order_no = ? AND pay_channel = 'virtualpay' AND status IN ('pending', 'failed')
		   AND COALESCE(settlement_version, 0) IN (0, 5)
		   AND created_at < (NOW() - INTERVAL ? MINUTE)`,
		orderNo, expireMinutes,
	)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// MarkVirtualPayProviderTerminal applies a provider-confirmed CLOSED/REVOKED
// state without ever overwriting a concurrent successful settlement.
func (m *UserOrderModel) MarkVirtualPayProviderTerminal(orderNo string) (bool, error) {
	result, err := m.DB.Exec(
		`UPDATE user_orders SET status = 'failed', settlement_version = CASE settlement_version WHEN 5 THEN 6 ELSE 3 END
		 WHERE order_no = ? AND pay_channel = 'virtualpay'
		   AND status IN ('pending', 'failed')
		   AND COALESCE(settlement_version, 0) IN (0, 5)`,
		orderNo,
	)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// MarkRechargeSettlementReview durably blocks every automatic fulfillment
// path after contradictory provider evidence or an ambiguous historical state.
// A cancelled order belongs here too: its attested payment can still arrive.
func (m *UserOrderModel) MarkRechargeSettlementReview(orderNo string) (bool, error) {
	result, err := m.DB.Exec(
		`UPDATE user_orders SET settlement_version = ?
		 WHERE order_no = ? AND type = 'recharge'
		   AND status IN ('pending', 'failed', 'cancelled', 'delivering', 'success')
		   AND COALESCE(settlement_version, 0) NOT IN (?, ?, ?)`,
		RechargeSettlementVersionManualReview, orderNo,
		RechargeSettlementVersionAtomic, RechargeSettlementVersionLegacyVerified, RechargeSettlementVersionManualReview,
	)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func isMySQLDuplicateColumn(err error) bool {
	var mysqlErr *mysql.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1060
}

// GetByOrderNo 根据订单号查询订单
func (m *UserOrderModel) GetByOrderNo(orderNo string) (*UserOrder, error) {
	query := `SELECT id, user_id, designer_user_id, template_id, order_no, type, order_category, amount, status, review_status, title, description,
	                 COALESCE(pay_channel, 'wechatpay'), COALESCE(pay_mode, ''), COALESCE(product_id, ''), COALESCE(amount_fen, 0),
	                 COALESCE(deliver_reported, 0), COALESCE(deliver_report_attempts, 0), COALESCE(openid, ''), xpay_env, COALESCE(settlement_version,0), completed_at, created_at
	          FROM user_orders WHERE order_no = ?`
	o := &UserOrder{}
	var templateID sql.NullInt64
	var completedAt sql.NullTime
	err := m.DB.QueryRow(query, orderNo).Scan(
		&o.ID, &o.UserID, &o.DesignerUserID, &templateID, &o.OrderNo, &o.Type, &o.OrderCategory, &o.Amount, &o.Status, &o.ReviewStatus, &o.Title, &o.Description,
		&o.PayChannel, &o.PayMode, &o.ProductID, &o.AmountFen, &o.DeliverReported, &o.DeliverReportAttempts, &o.OpenID, &o.XPayEnv, &o.SettlementVersion, &completedAt, &o.CreatedAt)
	if err != nil {
		return nil, err
	}
	if templateID.Valid {
		tid := templateID.Int64
		o.TemplateID = &tid
	}
	if completedAt.Valid {
		o.CompletedAt = &completedAt.Time
	}
	return o, nil
}

func (m *UserOrderModel) GetByID(id int64) (*UserOrder, error) {
	query := `SELECT id, user_id, designer_user_id, template_id, order_no, type, order_category, amount, status, review_status, title, description,
	                 COALESCE(pay_channel, 'wechatpay'), COALESCE(pay_mode, ''), COALESCE(product_id, ''), COALESCE(amount_fen, 0),
	                 COALESCE(deliver_reported, 0), COALESCE(deliver_report_attempts, 0), COALESCE(openid, ''), xpay_env, COALESCE(settlement_version,0), completed_at, created_at
	          FROM user_orders WHERE id = ?`
	o := &UserOrder{}
	var templateID sql.NullInt64
	var completedAt sql.NullTime
	err := m.DB.QueryRow(query, id).Scan(&o.ID, &o.UserID, &o.DesignerUserID, &templateID, &o.OrderNo, &o.Type, &o.OrderCategory, &o.Amount, &o.Status, &o.ReviewStatus, &o.Title, &o.Description,
		&o.PayChannel, &o.PayMode, &o.ProductID, &o.AmountFen, &o.DeliverReported, &o.DeliverReportAttempts, &o.OpenID, &o.XPayEnv, &o.SettlementVersion, &completedAt, &o.CreatedAt)
	if err != nil {
		return nil, err
	}
	if templateID.Valid {
		tid := templateID.Int64
		o.TemplateID = &tid
	}
	if completedAt.Valid {
		o.CompletedAt = &completedAt.Time
	}
	return o, nil
}

func (m *UserOrderModel) GetPendingCertificationOrderByUserAndApplication(userID, applicationID int64) (*UserOrder, error) {
	description := "certification:" + strconv.FormatInt(applicationID, 10)
	query := `SELECT id, user_id, designer_user_id, template_id, order_no, type, order_category, amount, status, review_status, title, description,
	                 COALESCE(pay_channel, 'wechatpay'), COALESCE(pay_mode, ''), COALESCE(product_id, ''), COALESCE(amount_fen, 0),
	                 COALESCE(deliver_reported, 0), COALESCE(deliver_report_attempts, 0), COALESCE(openid, ''), completed_at, created_at
	          FROM user_orders
	          WHERE user_id = ? AND type = 'certification' AND description = ? AND status IN ('pending', 'failed')
	          ORDER BY id DESC LIMIT 1`
	o := &UserOrder{}
	var templateID sql.NullInt64
	var completedAt sql.NullTime
	err := m.DB.QueryRow(query, userID, description).Scan(
		&o.ID, &o.UserID, &o.DesignerUserID, &templateID, &o.OrderNo, &o.Type, &o.OrderCategory, &o.Amount, &o.Status, &o.ReviewStatus, &o.Title, &o.Description,
		&o.PayChannel, &o.PayMode, &o.ProductID, &o.AmountFen, &o.DeliverReported, &o.DeliverReportAttempts, &o.OpenID, &completedAt, &o.CreatedAt)
	if err != nil {
		return nil, err
	}
	if templateID.Valid {
		tid := templateID.Int64
		o.TemplateID = &tid
	}
	if completedAt.Valid {
		o.CompletedAt = &completedAt.Time
	}
	return o, nil
}

// UpdateStatus 更新订单状态
func (m *UserOrderModel) UpdateStatus(orderNo, status string) error {
	query := `UPDATE user_orders SET status = ?, completed_at = CASE WHEN ? = 'success' THEN NOW() ELSE completed_at END WHERE order_no = ? AND type NOT IN ('certification','withdraw')
    AND NOT (type='recharge' AND COALESCE(pay_channel,'')='virtualpay' AND (status IN ('refunding','refunded') OR ? IN ('refunding','refunded')))`
	result, err := m.DB.Exec(query, status, status, orderNo, status)
	return m.checkStatusWrite(result, err, "SELECT type,status,COALESCE(pay_channel,'') FROM user_orders WHERE order_no=?", orderNo, status)
}

func (m *UserOrderModel) UpdateStatusByID(id int64, status string) error {
	query := `UPDATE user_orders SET status = ?, completed_at = CASE WHEN ? = 'success' THEN NOW() WHEN ? = 'cancelled' THEN NULL ELSE completed_at END WHERE id = ? AND type NOT IN ('certification','withdraw')
    AND NOT (type='recharge' AND COALESCE(pay_channel,'')='virtualpay' AND (status IN ('refunding','refunded') OR ? IN ('refunding','refunded')))`
	result, err := m.DB.Exec(query, status, status, status, id, status)
	return m.checkStatusWrite(result, err, "SELECT type,status,COALESCE(pay_channel,'') FROM user_orders WHERE id=?", id, status)
}

// MySQL can also return zero for an unchanged, non-certification order.
// Preserve that idempotent behavior while reporting rejected direct writes.
func (m *UserOrderModel) checkStatusWrite(result sql.Result, err error, lookup string, key any, requested string) error {
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 0 {
		return err
	}
	var typ, current, channel string
	if err := m.DB.QueryRow(lookup, key).Scan(&typ, &current, &channel); err != nil {
		return err
	}
	if typ == "recharge" && channel == "virtualpay" && (current == "refunding" || current == "refunded" || requested == "refunding" || requested == "refunded") {
		return ErrVirtualPayRefundConflict
	}
	if typ == "withdraw" {
		return ErrWithdrawalReview
	}
	if typ == "certification" {
		return ErrCertificationPaymentReview
	}
	return nil
}

func (m *UserOrderModel) CancelPendingByID(userID, id int64) error {
	query := `UPDATE user_orders SET status = 'cancelled', completed_at = NULL WHERE id = ? AND user_id = ? AND status = 'pending' AND type NOT IN ('certification','withdraw')`
	result, err := m.DB.Exec(query, id, userID)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (m *UserOrderModel) HideByID(userID, id int64) error {
	query := `UPDATE user_orders SET user_deleted = 1, user_deleted_at = NOW() WHERE id = ? AND user_id = ? AND COALESCE(user_deleted, 0) = 0`
	result, err := m.DB.Exec(query, id, userID)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (m *UserOrderModel) UpdateReviewStatus(id int64, reviewStatus string) error {
	query := `UPDATE user_orders SET review_status = ? WHERE id = ?`
	_, err := m.DB.Exec(query, reviewStatus, id)
	return err
}

// GenerateOrderNo 生成订单号
func GenerateOrderNo(prefix string) string {
	return fmt.Sprintf("%s%d%04d", prefix, time.Now().UnixMilli(), time.Now().Nanosecond()%10000)
}

// List 分页查询用户订单，typ 为空或 all 表示全部
func (m *UserOrderModel) List(userID int64, typ string, limit, offset int) ([]*UserOrder, int64, error) {
	where := "user_id = ? AND COALESCE(user_deleted, 0) = 0"
	args := []interface{}{userID}
	if typ != "" && typ != "all" {
		where += " AND type = ?"
		args = append(args, typ)
	}

	var total int64
	countQuery := "SELECT COUNT(*) FROM user_orders WHERE " + where
	if err := m.DB.QueryRow(countQuery, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	args = append(args, limit, offset)
	query := `SELECT id, user_id, designer_user_id, template_id, order_no, type, order_category, amount, status, review_status, title, description, COALESCE(amount_fen, 0), COALESCE(pay_channel,'wechatpay'), completed_at, created_at
	          FROM user_orders WHERE ` + where + `
	          ORDER BY created_at DESC LIMIT ? OFFSET ?`
	rows, err := m.DB.Query(query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var list []*UserOrder
	for rows.Next() {
		o := &UserOrder{}
		var templateID sql.NullInt64
		var completedAt sql.NullTime
		if err := rows.Scan(&o.ID, &o.UserID, &o.DesignerUserID, &templateID, &o.OrderNo, &o.Type, &o.OrderCategory, &o.Amount, &o.Status, &o.ReviewStatus, &o.Title, &o.Description, &o.AmountFen, &o.PayChannel, &completedAt, &o.CreatedAt); err != nil {
			return nil, 0, err
		}
		if templateID.Valid {
			tid := templateID.Int64
			o.TemplateID = &tid
		}
		if completedAt.Valid {
			o.CompletedAt = &completedAt.Time
		}
		list = append(list, o)
	}
	return list, total, nil
}

func (m *UserOrderModel) ListVirtualPayGoodsDeliverReportPending(limit int) ([]*VirtualPayOrderMeta, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := m.DB.Query(
		`SELECT order_no, user_id, COALESCE(openid, ''), status, type, COALESCE(pay_mode, ''), COALESCE(product_id, ''), COALESCE(amount_fen, 0), xpay_env, COALESCE(settlement_version, 0)
		 FROM user_orders
		 WHERE pay_channel = 'virtualpay'
		   AND status = 'success'
		   AND pay_mode = 'short_series_goods'
		   AND (type <> 'certification' OR (xpay_env IN (0,1) AND COALESCE(openid,'') <> ''))
		   AND (type <> 'recharge' OR COALESCE(settlement_version,0) <> 4)
		   AND COALESCE(deliver_reported, 0) = 0
		   AND COALESCE(deliver_report_attempts, 0) < 10
		 ORDER BY completed_at ASC, created_at ASC
		 LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]*VirtualPayOrderMeta, 0)
	for rows.Next() {
		meta := &VirtualPayOrderMeta{}
		if err := rows.Scan(&meta.OrderNo, &meta.UserID, &meta.OpenID, &meta.Status, &meta.Type, &meta.PayMode, &meta.ProductID, &meta.AmountFen, &meta.XPayEnv, &meta.SettlementVersion); err != nil {
			return nil, err
		}
		list = append(list, meta)
	}
	return list, rows.Err()
}

type UserOrderSummary struct {
	TotalOrders int64
	TotalAmount int64
	MonthOrders int64
	MonthAmount int64
	TotalStones float64
	MonthStones float64
}

// Summary keeps the legacy totals and also returns comparable stone totals.
func (m *UserOrderModel) Summary(userID, coinRatio int64) (UserOrderSummary, error) {
	var summary UserOrderSummary
	err := m.DB.QueryRow(`
		SELECT COUNT(*), COALESCE(SUM(ABS(amount)), 0),
		       COALESCE(SUM(current_month), 0), COALESCE(SUM(IF(current_month, ABS(amount), 0)), 0),
		       COALESCE(SUM(ABS(amount_stones)), 0), COALESCE(SUM(IF(current_month, ABS(amount_stones), 0)), 0)
		FROM (
		    SELECT amount, created_at >= DATE_FORMAT(NOW(), '%Y-%m-01 00:00:00') AS current_month,
		           CASE WHEN type = 'certification' OR order_category = 'certification'
		                THEN IF(amount_fen > 0, amount_fen * ? / 100, amount * ?)
		                ELSE amount END AS amount_stones
		    FROM user_orders WHERE user_id = ? AND COALESCE(user_deleted, 0) = 0
		) AS visible_orders
	`, coinRatio, coinRatio, userID).Scan(
		&summary.TotalOrders, &summary.TotalAmount, &summary.MonthOrders, &summary.MonthAmount,
		&summary.TotalStones, &summary.MonthStones,
	)
	return summary, err
}

// SummaryByDesignerUserID 统计某设计师被下单的真实订单数
func (m *UserOrderModel) SummaryByDesignerUserID(designerUserID int64) (totalOrders int64, monthOrders int64, err error) {
	err = m.DB.QueryRow(`
		SELECT COUNT(*)
		FROM user_orders
		WHERE designer_user_id = ? AND status = 'success'
	`, designerUserID).Scan(&totalOrders)
	if err != nil {
		return 0, 0, err
	}
	err = m.DB.QueryRow(`
		SELECT COUNT(*)
		FROM user_orders
		WHERE designer_user_id = ? AND status = 'success'
		  AND created_at >= DATE_FORMAT(NOW(), '%Y-%m-01 00:00:00')
	`, designerUserID).Scan(&monthOrders)
	if err != nil {
		return 0, 0, err
	}
	return totalOrders, monthOrders, nil
}

func (m *UserOrderModel) HasSuccessfulRecharge(userID int64) (bool, error) {
	return hasSuccessfulRecharge(context.Background(), m.DB, userID)
}

func hasSuccessfulRecharge(ctx context.Context, db SQLRowQueryer, userID int64) (bool, error) {
	var count int64
	err := db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM user_orders
		WHERE user_id = ? AND type = 'recharge' AND status = 'success' AND settlement_version <> 4 AND amount > 0 AND COALESCE(order_category, '') IN ('', 'recharge')
	`, userID).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

const LegacyDownloadEntitlementSnapshotKey = "pre_managed_membership_v1"

// LegacyDownloadEntitlement resolves the finite, order-backed compatibility
// grant for customers who predate managed memberships. Until the explicit
// snapshot migration has completed, it retains the old strict recharge check
// so a code-first deployment cannot accidentally deny existing customers.
// Once complete, later orders can never enter through this read path.
func (m *UserOrderModel) LegacyDownloadEntitlement(userID int64) (eligible bool, snapshotReady bool, err error) {
	if m == nil || m.DB == nil || userID <= 0 {
		return false, false, nil
	}
	return legacyDownloadEntitlement(context.Background(), m.DB, userID)
}

func legacyDownloadEntitlement(ctx context.Context, db SQLRowQueryer, userID int64) (eligible bool, snapshotReady bool, err error) {
	var ready int
	err = db.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM legacy_download_entitlement_snapshots
			WHERE snapshot_key = ? AND completed_at IS NOT NULL
		)
	`, LegacyDownloadEntitlementSnapshotKey).Scan(&ready)
	if err != nil {
		var mysqlErr *mysql.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == 1146 {
			eligible, err = hasSuccessfulRecharge(ctx, db, userID)
			return eligible, false, err
		}
		return false, false, err
	}
	if ready == 0 {
		eligible, err = hasSuccessfulRecharge(ctx, db, userID)
		return eligible, false, err
	}

	var count int64
	err = db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM legacy_download_entitlements entitlement
		JOIN user_orders source_order ON source_order.id = entitlement.order_id
		WHERE entitlement.user_id = ?
		  AND entitlement.snapshot_key = ?
		  AND source_order.user_id = entitlement.user_id
		  AND source_order.order_no = entitlement.order_no
		  AND source_order.type = 'recharge'
		  AND source_order.status = 'success' AND source_order.settlement_version <> 4
		  AND source_order.amount > 0
		  AND COALESCE(source_order.order_category, '') IN ('', 'recharge')
	`, userID, LegacyDownloadEntitlementSnapshotKey).Scan(&count)
	if err != nil {
		return false, true, err
	}
	return count > 0, true, nil
}

func (m *UserOrderModel) LegacyDownloadEntitlementSnapshotReady() (bool, error) {
	if m == nil || m.DB == nil {
		return false, nil
	}
	var ready int
	err := m.DB.QueryRow(`SELECT EXISTS(
		SELECT 1 FROM legacy_download_entitlement_snapshots
		WHERE snapshot_key = ? AND completed_at IS NOT NULL
	)`, LegacyDownloadEntitlementSnapshotKey).Scan(&ready)
	if err != nil {
		var mysqlErr *mysql.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == 1146 {
			return false, nil
		}
		return false, err
	}
	return ready == 1, nil
}

// 退款在同一笔充值原单上改状态。只累计仍成功的原单，整笔退款净额为零。
// 保留按用户分组的零值，只有退款记录的用户也能在批量核对中查到。
const wechatCoinMirrorSum = "COALESCE(SUM(CASE WHEN status = 'success' THEN amount ELSE 0 END), 0)"

// WechatCoinMirrorByUsers 批量计算微信侧代币在账的本地镜像。
// 退款中、待核及失败订单均不计入。渠道实测以独立的余额回读为准。
//
// 消费类订单不参与：AI 消费只扣本地灵石，不动微信代币账本；
// 道具模式（认证费/报告）走 goodsPrice 直接扣钱，同样不占代币账本。
// userIDs 为空时返回空 map。
func (m *UserOrderModel) WechatCoinMirrorByUsers(userIDs []int64) (map[int64]int64, error) {
	result := make(map[int64]int64, len(userIDs))
	if len(userIDs) == 0 {
		return result, nil
	}
	placeholders := strings.TrimRight(strings.Repeat("?,", len(userIDs)), ",")
	args := make([]interface{}, 0, len(userIDs)+3)
	args = append(args, "virtualpay", "short_series_coin", "recharge")
	for _, id := range userIDs {
		args = append(args, id)
	}
	query := `SELECT user_id, ` + wechatCoinMirrorSum + `
	          FROM user_orders
	          WHERE pay_channel = ? AND pay_mode = ? AND type = ? AND user_id IN (` + placeholders + `)
	          GROUP BY user_id`
	rows, err := m.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var userID, mirror int64
		if err := rows.Scan(&userID, &mirror); err != nil {
			return nil, err
		}
		result[userID] = mirror
	}
	return result, rows.Err()
}

// WechatCoinMirrorByUser 单用户镜像值，无虚拟支付代币充值记录时返回 0。
func (m *UserOrderModel) WechatCoinMirrorByUser(userID int64) (int64, error) {
	mirrors, err := m.WechatCoinMirrorByUsers([]int64{userID})
	if err != nil {
		return 0, err
	}
	return mirrors[userID], nil
}

// OrderFundStats 管理端订单中心的全站资金统计带（与列表筛选无关的全局口径）。
type OrderFundStats struct {
	// 今日虚拟支付代币充值（仅统计已成功；元与灵石同源）
	TodayRechargeFen    int64 `json:"today_recharge_fen"`
	TodayRechargeCount  int64 `json:"today_recharge_count"`
	TodayRechargeStones int64 `json:"today_recharge_stones"`
	// 全站微信侧代币在账合计 = 所有用户仍处于成功状态的虚拟代币充值之和
	WechatMirrorTotal int64 `json:"wechat_mirror_total"`
	// 全站本地灵石余额合计（小程序用户）
	LocalStonesTotal int64 `json:"local_stones_total"`
	// 待处理异常（口径同"仅看异常单"：待资金核对+失败+待处理+卡发货+卡退款）
	ExceptionCount int64 `json:"exception_count"`
}

// FundStatsForManagement 全站资金统计。已本地消费 = WechatMirrorTotal − LocalStonesTotal
// 由前端计算展示（净差额，含邀请/签到等非虚拟支付来源灵石的净影响）。
func (m *UserOrderModel) FundStatsForManagement() (*OrderFundStats, error) {
	stats := &OrderFundStats{}
	err := m.DB.QueryRow(`
		SELECT COUNT(*), COALESCE(SUM(amount_fen), 0), COALESCE(SUM(amount), 0)
		FROM user_orders
		WHERE type = 'recharge' AND pay_channel = 'virtualpay' AND pay_mode = 'short_series_coin'
		  AND status = 'success' AND created_at >= CURDATE()
	`).Scan(&stats.TodayRechargeCount, &stats.TodayRechargeFen, &stats.TodayRechargeStones)
	if err != nil {
		return nil, err
	}
	err = m.DB.QueryRow(`
		SELECT ` + wechatCoinMirrorSum + `
		FROM user_orders
		WHERE type = 'recharge' AND pay_channel = 'virtualpay' AND pay_mode = 'short_series_coin'
	`).Scan(&stats.WechatMirrorTotal)
	if err != nil {
		return nil, err
	}
	err = m.DB.QueryRow(`SELECT COALESCE(SUM(stones), 0) FROM users WHERE user_type = 'miniprogram'`).Scan(&stats.LocalStonesTotal)
	if err != nil {
		return nil, err
	}
	whereSQL, args := m.buildManagementWhere("", "all", "all", orderStatusFilterException, "all", "", "")
	err = m.DB.QueryRow(`SELECT COUNT(*) FROM user_orders o LEFT JOIN users u ON u.id = o.user_id`+whereSQL, args...).Scan(&stats.ExceptionCount)
	if err != nil {
		return nil, err
	}
	return stats, nil
}

// StatusCountsForManagement 按当前筛选（忽略状态维度）统计各状态订单数，
// 供订单中心状态 Tab 显示计数。status 传空即不含状态条件。
func (m *UserOrderModel) StatusCountsForManagement(keyword, orderType, orderCategory, payChannel, startDate, endDate string) (map[string]int64, error) {
	whereSQL, args := m.buildManagementWhere(keyword, orderType, orderCategory, "", payChannel, startDate, endDate)
	rows, err := m.DB.Query(`SELECT o.status, COUNT(*) FROM user_orders o LEFT JOIN users u ON u.id = o.user_id`+whereSQL+` GROUP BY o.status`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[string]int64)
	for rows.Next() {
		var status string
		var n int64
		if err := rows.Scan(&status, &n); err != nil {
			return nil, err
		}
		counts[status] = n
	}
	return counts, rows.Err()
}

// ListRecentVirtualpayCoinUserIDs 最近有过虚拟支付代币充值的用户（批量顺路校准用），
// 按最近充值时间倒序，只返回最少必要字段。
func (m *UserOrderModel) ListRecentVirtualpayCoinUserIDs(limit int) ([]int64, error) {
	if limit <= 0 {
		limit = 300
	}
	rows, err := m.DB.Query(`
		SELECT user_id, MAX(created_at) AS last_at
		FROM user_orders
		WHERE type = 'recharge' AND pay_channel = 'virtualpay' AND pay_mode = 'short_series_coin'
		GROUP BY user_id
		ORDER BY last_at DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// orderStatusFilterException 是管理端订单列表 status 参数的特殊取值。
const (
	// orderStatusFilterException "仅看异常单"：待资金核对 + 失败 + 待处理 + 卡单（见下两个阈值）。
	orderStatusFilterException = "exception"
	// orderStuckDeliveringMinutes 发货中(delivering)超过该时长视为卡单。
	// 补偿任务 2 分钟即开始推进（virtualpayCompensateStaleMinutes），5 分钟仍未完成
	// 说明发货链路反复失败，运营应介入。
	orderStuckDeliveringMinutes = 5
	// orderStuckRefundingMinutes 退款中(refunding)超过该时长视为卡单。
	// 与补偿任务的微信侧核对阈值（refundRefundingStaleMinutes）保持一致。
	orderStuckRefundingMinutes = 10
)

func (m *UserOrderModel) buildManagementWhere(keyword, orderType, orderCategory, status, payChannel, startDate, endDate string) (string, []interface{}) {
	where := []string{"u.user_type = 'miniprogram'"}
	args := make([]interface{}, 0)
	if keyword != "" {
		likeKeyword := "%" + keyword + "%"
		where = append(where, "(u.username LIKE ? OR CAST(o.user_id AS CHAR) LIKE ? OR o.order_no LIKE ? OR o.title LIKE ?)")
		args = append(args, likeKeyword, likeKeyword, likeKeyword, likeKeyword)
	}
	if orderType != "" && orderType != "all" {
		where = append(where, "o.type = ?")
		args = append(args, orderType)
	}
	if orderCategory != "" && orderCategory != "all" {
		where = append(where, "o.order_category = ?")
		args = append(args, orderCategory)
	}
	switch {
	case status == orderStatusFilterException:
		// "仅看异常单"：必须在服务端对全量数据筛选，前端只过滤当前页会漏掉其他页的异常单。
		// 字面量展开，不产生绑定参数。delivering/refunding 是正常流转的中间态，
		// 只有限时超过阈值（卡单）才计入异常，避免把正在支付/退款的单全部标红。
		where = append(where, "((o.type = 'recharge' AND COALESCE(o.settlement_version, 0) = 4)"+
			" OR o.status IN ('failed', 'pending')"+
			" OR (o.type = 'certification' AND o.status = 'payment_review')"+
			" OR (o.status = 'delivering' AND o.created_at < (NOW() - INTERVAL "+strconv.Itoa(orderStuckDeliveringMinutes)+" MINUTE))"+
			" OR (o.status = 'refunding' AND o.updated_at < (NOW() - INTERVAL "+strconv.Itoa(orderStuckRefundingMinutes)+" MINUTE)))")
	case status != "" && status != "all":
		where = append(where, "o.status = ?")
		args = append(args, status)
	}
	if payChannel != "" && payChannel != "all" {
		where = append(where, "COALESCE(o.pay_channel, 'wechatpay') = ?")
		args = append(args, payChannel)
	}
	if startDate != "" {
		where = append(where, "o.created_at >= ?")
		args = append(args, startDate+" 00:00:00")
	}
	if endDate != "" {
		where = append(where, "o.created_at <= ?")
		args = append(args, endDate+" 23:59:59")
	}
	return " WHERE " + strings.Join(where, " AND "), args
}

func (m *UserOrderModel) ListForManagement(keyword, orderType, orderCategory, status, payChannel, startDate, endDate string, limit, offset int) ([]*OrderManagementItem, int64, error) {
	whereSQL, args := m.buildManagementWhere(keyword, orderType, orderCategory, status, payChannel, startDate, endDate)
	countQuery := `SELECT COUNT(*) FROM user_orders o LEFT JOIN users u ON u.id = o.user_id` + whereSQL
	var total int64
	if err := m.DB.QueryRow(countQuery, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	queryArgs := append(append([]interface{}{}, args...), limit, offset)
	query := `
		SELECT o.id, o.user_id, COALESCE(u.username, ''), COALESCE(p.nickname, ''), o.designer_user_id, o.template_id, o.order_no, o.type, o.order_category,
		       o.amount, o.status, o.review_status, o.title, o.description,
		       COALESCE(o.pay_channel, 'wechatpay'), COALESCE(o.pay_mode, ''), COALESCE(o.product_id, ''), COALESCE(o.amount_fen, 0),
		       COALESCE(o.deliver_reported, 0), COALESCE(o.deliver_report_attempts, 0), COALESCE(o.settlement_version, 0), o.completed_at, o.created_at,
		       w.paid_fee_fen, COALESCE(w.amount_match, 'unknown'), COALESCE(w.wxpay_order_id, '')
		FROM user_orders o
		LEFT JOIN users u ON u.id = o.user_id
		LEFT JOIN user_profiles p ON p.user_id = o.user_id
		LEFT JOIN wechat_order_evidence w ON w.order_no = o.order_no` + whereSQL + `
		ORDER BY o.created_at DESC
		LIMIT ? OFFSET ?`
	rows, err := m.DB.Query(query, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	list := make([]*OrderManagementItem, 0)
	for rows.Next() {
		item := &OrderManagementItem{}
		var templateID sql.NullInt64
		var completedAt sql.NullTime
		var wechatPaidFen sql.NullInt64
		if err := rows.Scan(&item.ID, &item.UserID, &item.Username, &item.Nickname, &item.DesignerUserID, &templateID, &item.OrderNo, &item.Type, &item.OrderCategory, &item.Amount, &item.Status, &item.ReviewStatus, &item.Title, &item.Description,
			&item.PayChannel, &item.PayMode, &item.ProductID, &item.AmountFen, &item.DeliverReported, &item.DeliverReportAttempts, &item.SettlementVersion, &completedAt, &item.CreatedAt,
			&wechatPaidFen, &item.WechatPayMatch, &item.WxpayOrderID); err != nil {
			return nil, 0, err
		}
		if wechatPaidFen.Valid {
			v := wechatPaidFen.Int64
			item.WechatPaidFen = &v
		}
		if templateID.Valid {
			tid := templateID.Int64
			item.TemplateID = &tid
		}
		if completedAt.Valid {
			item.CompletedAt = &completedAt.Time
		}
		list = append(list, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	// 按本页用户批量填充微信侧代币镜像（一次聚合查询，避免每行 JOIN 派生表）
	userIDs := make([]int64, 0, len(list))
	for _, item := range list {
		userIDs = append(userIDs, item.UserID)
	}
	mirrors, err := m.WechatCoinMirrorByUsers(userIDs)
	if err != nil {
		return nil, 0, err
	}
	for _, item := range list {
		item.WechatCoinMirror = mirrors[item.UserID]
	}
	return list, total, nil
}

func (m *UserOrderModel) SummaryForManagement(keyword, orderType, orderCategory, status, payChannel, startDate, endDate string) (*OrderManagementSummary, error) {
	whereSQL, args := m.buildManagementWhere(keyword, orderType, orderCategory, status, payChannel, startDate, endDate)
	query := `
		SELECT COUNT(*),
		       COALESCE(SUM(CASE WHEN o.status = 'success' AND o.amount > 0 THEN o.amount ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN o.status = 'success' THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN o.status = 'pending' THEN 1 ELSE 0 END), 0)
		FROM user_orders o
		LEFT JOIN users u ON u.id = o.user_id` + whereSQL
	summary := &OrderManagementSummary{}
	if err := m.DB.QueryRow(query, args...).Scan(&summary.TotalCount, &summary.SuccessAmount, &summary.SuccessCount, &summary.PendingCount); err != nil {
		return nil, err
	}
	return summary, nil
}
