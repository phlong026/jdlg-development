package route

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"service/component"
	"service/component/wechatpay"
	"service/config"
	"service/function"
	"service/model"
)

// RegisterCertificationRoutes shares the same price and payment providers as
// prepare and confirm. A signed order never takes a fresh catalog price.
func RegisterCertificationRoutes(r *gin.RouterGroup, cfg *config.Config, deps VirtualPayDeps) {
	registerCertificationRoutes(r, cfg, deps, func(ctx context.Context, app *model.CertificationApplication) (bool, string, error) {
		if app.Type == model.CertificationTypeDesigner {
			return component.VerifyIDCardTwo(ctx, cfg.AliyunSMS, app.RealName, app.IDCardNo)
		}
		return component.VerifyEnterpriseThree(ctx, cfg.AliyunSMS, app.CompanyName, app.CreditCode, app.LegalPerson)
	})
}

func registerCertificationRoutes(r *gin.RouterGroup, cfg *config.Config, deps VirtualPayDeps, verify func(context.Context, *model.CertificationApplication) (bool, string, error)) {
	certificationModel, userOrderModel := deps.CertificationModel, deps.UserOrderModel
	registerCertificationReverify(r, certificationModel, verify)
	r.POST("/certification/apply", func(c *gin.Context) {
		codeSession := GetTokenCodeSession(c)
		if codeSession == nil {
			c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未登录"})
			return
		}
		var req struct {
			VirtualOnly     bool   `json:"virtual_only"`
			Code            string `json:"code"` // wx.login 的 code，用于调起支付
			Type            string `json:"type" binding:"required,oneof=designer enterprise"`
			RealName        string `json:"real_name" binding:"required"`
			IDCardNo        string `json:"id_card_no" binding:"required"`
			IdentityType    string `json:"identity_type"`     // 认证身份：设计师/施工队/企业主等
			CompanyName     string `json:"company_name"`      // 企业必填
			CreditCode      string `json:"credit_code"`       // 企业必填
			LegalPerson     string `json:"legal_person"`      // 企业必填
			ExtraDocsRemark string `json:"extra_docs_remark"` // 其他证件说明（选填）
		}
		if err := bindPaymentJSON(c, &req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "参数错误: " + err.Error()})
			return
		}
		if req.Type == model.CertificationTypeEnterprise {
			if req.CompanyName == "" || req.CreditCode == "" || req.LegalPerson == "" {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "企业认证需填写企业名称、统一社会信用代码、法人姓名"})
				return
			}
		}

		app := &model.CertificationApplication{
			UserID:          codeSession.UserID,
			Type:            req.Type,
			RealName:        req.RealName,
			IDCardNo:        req.IDCardNo,
			CompanyName:     req.CompanyName,
			CreditCode:      req.CreditCode,
			LegalPerson:     req.LegalPerson,
			ExtraDocsRemark: req.ExtraDocsRemark,
			IdentityType:    req.IdentityType,
			Status:          model.CertificationStatusPendingPayment,
		}

		if certificationModel == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"code": 503, "msg": "认证服务暂不可用"})
			return
		}
		if err := certificationModel.ValidateAccountConsistency(app, 0); err != nil {
			certificationSubmissionError(c, err)
			return
		}

		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		aliyunPassed, aliyunMsg, verificationErr := verify(ctx, app)
		contextErr := ctx.Err()
		cancel()
		if verificationErr != nil || contextErr != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"code": 503, "msg": "实名认证服务暂不可用，请稍后再试"})
			return
		}
		if !aliyunPassed {
			msg := "基础核验未通过"
			if aliyunMsg != "" {
				msg += "：" + aliyunMsg
			}
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": msg})
			return
		}

		if userOrderModel == nil || userOrderModel.DB != certificationModel.DB || (!cfg.VirtualPay.Enabled && (req.VirtualOnly || !cfg.WechatPay.Enabled)) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"code": 503, "msg": "认证支付暂未开放"})
			return
		}
		quote, err := certificationQuote(cfg, deps.PricingConfigModel, app)
		if err != nil {
			certificationQuoteError(c, err)
			return
		}
		app.AliyunPassed = true
		app.AliyunMsg = aliyunMsg
		if cfg.VirtualPay.Enabled {
			if err := certificationModel.CreateWithVirtualPaymentOrder(app, quote); err != nil {
				certificationSubmissionError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "请通过虚拟支付完成支付", "data": gin.H{
				"application_id": app.ID, "need_payment": true, "amount_fen": quote.AmountFen, "order_no": quote.OrderNo,
				"pay_channel": "virtualpay", "cert_type": app.Type, "product_id": quote.ProductID,
			}})
			return
		}
		amountFen, title := quote.AmountFen, quote.Title
		orderNo := model.GenerateOrderNo("CF")
		if err := certificationModel.CreateWithPaymentOrder(app, userOrderModel, orderNo, title, amountFen); err != nil {
			certificationSubmissionError(c, err)
			return
		}
		// The first response is only a quote. A valid login code alone is
		// not consent to charge a newly determined price.
		c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "请确认认证费用后继续支付", "data": gin.H{
			"application_id": app.ID, "pay_channel": "wechatpay", "cert_type": app.Type,
			"order_no": orderNo, "amount_fen": amountFen, "need_payment": true,
		}})
	})

	r.POST("/certification/continue-pay", func(c *gin.Context) {
		codeSession := GetTokenCodeSession(c)
		if codeSession == nil {
			c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未登录"})
			return
		}
		if certificationModel == nil || userOrderModel == nil || userOrderModel.DB != certificationModel.DB || (!cfg.VirtualPay.Enabled && !cfg.WechatPay.Enabled) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"code": 503, "msg": "认证支付暂未开放"})
			return
		}
		var req struct {
			VirtualOnly   bool   `json:"virtual_only"`
			Code          string `json:"code" binding:"required"`
			ApplicationID int64  `json:"application_id"`
			AmountFen     int64  `json:"amount_fen"`
			OrderID       int64  `json:"order_id"`
			OrderNo       string `json:"order_no"`
		}
		if err := bindPaymentJSON(c, &req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "参数错误: " + err.Error()})
			return
		}
		var app *model.CertificationApplication
		var order *model.UserOrder
		var err error

		switch {
		case req.OrderID > 0:
			order, err = userOrderModel.GetByID(req.OrderID)
		case req.OrderNo != "":
			order, err = userOrderModel.GetByOrderNo(req.OrderNo)
		case req.ApplicationID > 0:
			app, err = certificationModel.GetByID(req.ApplicationID)
		default:
			app, err = certificationModel.GetPendingByUser(codeSession.UserID)
		}
		if err != nil {
			c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "未找到待支付认证申请"})
			return
		}

		if order != nil {
			if order.UserID != codeSession.UserID || order.Type != "certification" {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "当前认证订单不可继续支付"})
				return
			}
			appID := parseCertificationApplicationID(order.Description)
			if appID <= 0 || (req.ApplicationID > 0 && req.ApplicationID != appID) || (req.OrderNo != "" && req.OrderNo != order.OrderNo) {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "当前认证订单缺少关联工单"})
				return
			}
			app, err = certificationModel.GetByID(appID)
			if err != nil || app == nil {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "认证申请不存在"})
				return
			}
		}

		if app == nil || app.UserID != codeSession.UserID || app.Status != model.CertificationStatusPendingPayment {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "认证申请状态不允许继续支付"})
			return
		}
		prior, err := certificationModel.PendingPayment(codeSession.UserID, app.ID, nil, "")
		if err != nil {
			certificationPaymentError(c, err)
			return
		}
		if order != nil && (prior == nil || prior.OrderNo != order.OrderNo) {
			certificationPaymentError(c, model.ErrCertificationPaymentReview)
			return
		}
		order = prior
		if order == nil {
			if !cfg.VirtualPay.Enabled {
				certificationPaymentError(c, model.ErrCertificationPaymentReview)
				return
			}
			quote, priceErr := certificationQuote(cfg, deps.PricingConfigModel, app)
			if priceErr != nil {
				certificationQuoteError(c, priceErr)
				return
			}
			order, err = certificationModel.PendingPayment(codeSession.UserID, app.ID, quote, "")
			if err != nil {
				certificationPaymentError(c, err)
				return
			}
		}
		if order.PayChannel == "virtualpay" {
			if !cfg.VirtualPay.Enabled {
				certificationPaymentError(c, model.ErrCertificationPaymentReview)
				return
			}
			continueVirtualCertification(c, cfg, deps, app, order)
			return
		}
		if cfg.VirtualPay.Enabled || req.VirtualOnly || !cfg.WechatPay.Enabled || order.PayChannel != "wechatpay" {
			certificationPaymentError(c, model.ErrCertificationPaymentReview)
			return
		}
		amountFen, title := order.AmountFen, certProductTitle(certificationProduct(app.Type))
		if (req.OrderID <= 0 && req.OrderNo == "") || req.AmountFen != amountFen {
			certificationConsentRequired(c)
			return
		}
		params, err := buildCertificationPaymentParams(c, cfg, deps, app.UserID, req.Code, order.OrderNo, title, app.ID, amountFen)
		if err != nil {
			if errors.Is(err, model.ErrCertificationPaymentMismatch) || errors.Is(err, model.ErrCertificationPaymentReview) {
				certificationPaymentError(c, err)
				return
			}
			if statusErr := certificationModel.SetJSAPIPrepayStatus(order.OrderNo, app.UserID, "failed"); statusErr != nil {
				certificationPaymentError(c, statusErr)
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "调起支付失败，请稍后重试"})
			return
		}
		if statusErr := certificationModel.SetJSAPIPrepayStatus(order.OrderNo, app.UserID, "pending"); statusErr != nil {
			certificationPaymentError(c, statusErr)
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"code": 0,
			"msg":  "请完成支付后等待管理员审核",
			"data": gin.H{
				"application_id": app.ID,
				"pay_channel":    "wechatpay", "cert_type": app.Type,
				"order_id":     order.ID,
				"order_no":     order.OrderNo,
				"amount_fen":   amountFen,
				"payment":      params,
				"need_payment": true,
			},
		})
	})

	// 查询当前用户认证申请状态（含工单号与阶段文案）
	r.GET("/certification/status", func(c *gin.Context) {
		codeSession := GetTokenCodeSession(c)
		if codeSession == nil {
			c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未登录"})
			return
		}
		if certificationModel == nil {
			c.JSON(http.StatusOK, gin.H{"code": 0, "data": gin.H{"status": "", "can_withdraw": false, "can_use_designer": false, "application_id": 0, "stage": "", "stage_system": "", "stage_admin": ""}})
			return
		}
		latest, access, err := certificationModel.StatusAndSync(codeSession.UserID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "读取认证状态失败"})
			return
		}
		canWithdraw := latest.AllowsWithdrawal()
		refund := access.Refund
		refundID, refundType, refundIdentity := refund.ID, refund.Type, refund.IdentityType
		status := ""
		applicationID := int64(0)
		stage := ""
		stageSystem := ""
		stageAdmin := ""
		certType := ""
		identityType := ""
		realName := ""
		realNameMasked := ""
		idCardMasked := ""
		pendingOrderID := int64(0)
		pendingOrderNo := ""
		pendingOrderStatus := ""
		pendingChannel := ""
		pendingAmountFen := int64(0)
		canContinuePay := false
		if latest != nil {
			applicationID = latest.ID
			status = latest.EffectiveStatus()
			certType = latest.Type
			identityType = latest.IdentityType
			// 个人认证优先展示真实姓名，企业认证展示企业名称
			realName = latest.RealName
			if latest.Type == model.CertificationTypeEnterprise && latest.CompanyName != "" {
				realName = latest.CompanyName
			}
			if realName != "" {
				realNameMasked = maskRealName(realName)
			}
			if latest.IDCardNo != "" {
				idCardMasked = maskIDCard(latest.IDCardNo)
			}
			switch status {
			case model.CertificationRefundResolved:
				stage = "退款已复核，原资格保持冻结，如需认证请重新申请"
				stageSystem = stage
			case model.CertificationRefundReview:
				stage = "认证费已退款，相关资格已冻结，请联系客服复核"
				stageSystem = stage
			case model.CertificationVerificationRequired:
				stage = "请确认后重新核验原实名资料，无需重复付款"
				stageSystem = stage
			case model.CertificationStatusPendingPayment:
				stage = "待支付"
				stageSystem = "待支付"
				stageAdmin = ""
				if userOrderModel != nil {
					pendingOrder, paymentErr := certificationModel.PendingPayment(codeSession.UserID, latest.ID, nil, "")
					if paymentErr != nil {
						var conflict model.CertificationConflict
						if !errors.As(paymentErr, &conflict) {
							certificationPaymentError(c, paymentErr)
							return
						}
						pendingOrderStatus = model.CertificationPaymentReview
						stage = "支付待核对，请联系客服"
						stageSystem = stage
					} else if pendingOrder != nil {
						pendingOrderID = pendingOrder.ID
						pendingOrderNo = pendingOrder.OrderNo
						pendingOrderStatus = pendingOrder.Status
						pendingAmountFen = pendingOrder.AmountFen
						pendingChannel = pendingOrder.PayChannel
						canContinuePay = cfg.VirtualPay.Enabled && pendingChannel == "virtualpay" || !cfg.VirtualPay.Enabled && cfg.WechatPay.Enabled && pendingChannel == "wechatpay"
						if !canContinuePay {
							stage = "请联系客服核对原支付渠道"
							stageSystem = stage
						}
					} else if cfg.VirtualPay.Enabled {
						// Historical application created before any order existed.
						if quote, err := certificationQuote(cfg, deps.PricingConfigModel, latest); err == nil {
							pendingAmountFen = quote.AmountFen
							pendingChannel = "virtualpay"
							canContinuePay = true
						} else {
							stage = "认证报价暂不可用"
							stageSystem = stage
						}
					}
				}
			case model.CertificationStatusPendingReview:
				stage = "管理员审核中"
				stageSystem = "系统核验已通过"
				stageAdmin = "管理员审核中"
			case model.CertificationStatusApproved:
				stage = "已通过"
				stageSystem = "系统核验已通过"
				stageAdmin = "已通过"
			case model.CertificationStatusRejected:
				stage = "已拒绝"
				stageSystem = "系统核验已通过"
				stageAdmin = "已拒绝"
			default:
				stage = status
			}
		}
		c.JSON(http.StatusOK, gin.H{
			"code": 0,
			"data": gin.H{
				"user_id":               codeSession.UserID,
				"status":                status,
				"can_withdraw":          canWithdraw,
				"can_use_designer":      access.CanUseDesigner,
				"application_id":        applicationID,
				"pending_order_id":      pendingOrderID,
				"has_refund_review":     refundID > 0,
				"refund_application_id": refundID,
				"refund_cert_type":      refundType,
				"refund_identity_type":  refundIdentity,
				"pending_order_no":      pendingOrderNo,
				"pending_order_status":  pendingOrderStatus,
				"pending_pay_channel":   pendingChannel,
				"pending_amount_fen":    pendingAmountFen,
				"can_continue_pay":      canContinuePay,
				"stage":                 stage,
				"stage_system":          stageSystem,
				"stage_admin":           stageAdmin,
				"cert_type":             certType,
				"identity_type":         identityType,
				"real_name":             realName,
				"real_name_masked":      realNameMasked,
				"id_card_no_masked":     idCardMasked,
			},
		})
	})
}

func certificationSubmissionError(c *gin.Context, err error) {
	if errors.Is(err, model.ErrCertificationPaymentReview) {
		certificationPaymentError(c, err)
		return
	}
	var conflict model.CertificationConflict
	if errors.As(err, &conflict) {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": conflict.Error()})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "提交失败"})
}

func certificationProduct(typ string) string {
	if typ == model.CertificationTypeEnterprise {
		return "cert_enterprise"
	}
	return "cert_designer"
}

func orderAmountFen(o *model.UserOrder) int64 {
	if o.Type == "certification" && o.PayChannel == "wechatpay" && o.AmountFen == 0 {
		return o.Amount * 100
	}
	return o.AmountFen
}

func certificationQuote(cfg *config.Config, pricing *model.PricingConfigModel, app *model.CertificationApplication) (*model.VirtualPayOrderInput, error) {
	prices, err := resolveCertPriceOverrides(pricing)
	if err != nil {
		return nil, err
	}
	product := certificationProduct(app.Type)
	amount := prices[product]
	if amount <= 0 {
		amount = certProductPrice(cfg, product)
	}
	if amount <= 0 || !app.MatchesProduct(product) {
		return nil, errNoCertificationPrice
	}
	return newCertificationQuote(app.UserID, product, amount), nil
}

var errNoCertificationPrice = errors.New("认证价格未配置")

func newCertificationQuote(uid int64, product string, price int64) *model.VirtualPayOrderInput {
	return &model.VirtualPayOrderInput{OrderNo: model.GenerateOrderNo("VP"), UserID: uid, Type: "certification", OrderCategory: "certification", AmountFen: price, PayMode: "short_series_goods", Title: certProductTitle(product), ProductID: product}
}

func certificationQuoteError(c *gin.Context, err error) {
	if errors.Is(err, errNoCertificationPrice) {
		c.JSON(503, gin.H{"code": 503, "msg": "认证价格未配置，暂时无法支付"})
		return
	}
	c.JSON(500, gin.H{"code": 500, "msg": "读取认证价格失败"})
}

func certificationPaymentError(c *gin.Context, err error) {
	var conflict model.CertificationConflict
	if errors.As(err, &conflict) || errors.Is(err, model.ErrCertificationPaymentReview) || errors.Is(err, model.ErrCertificationPaymentMismatch) {
		c.JSON(http.StatusConflict, gin.H{"code": 409, "msg": "原支付订单待核对，请勿重复付款，请联系客服", "data": gin.H{"state": "REVIEW"}})
		return
	}
	c.JSON(500, gin.H{"code": 500, "msg": "核对认证订单失败"})
}

func continueVirtualCertification(c *gin.Context, cfg *config.Config, deps VirtualPayDeps, app *model.CertificationApplication, order *model.UserOrder) {
	data := gin.H{"application_id": app.ID, "cert_type": app.Type, "pay_channel": "virtualpay", "product_id": order.ProductID, "amount_fen": order.AmountFen, "need_payment": true, "order_no": order.OrderNo, "order_id": order.ID}
	if order.OpenID != "" {
		meta, err := deps.UserOrderModel.GetVirtualPayOrderMeta(order.OrderNo)
		if err != nil || meta.UserID != app.UserID || meta.XPayEnv == nil || meta.OpenID != order.OpenID || meta.ProductID != order.ProductID || meta.AmountFen != order.AmountFen {
			certificationPaymentError(c, model.ErrCertificationPaymentReview)
			return
		}
		state, err := advanceVirtualPayOrder(c.Request.Context(), cfg, deps, meta, "")
		if err != nil {
			certificationPaymentError(c, model.ErrCertificationPaymentReview)
			return
		}
		switch state {
		case "PAID":
			data["need_payment"] = false
			data["state"] = "PAID"
		case "CLOSED", "REVOKED":
			quote := newCertificationQuote(app.UserID, order.ProductID, order.AmountFen)
			replacement, err := deps.CertificationModel.PendingPayment(app.UserID, app.ID, quote, order.OrderNo)
			if err != nil {
				certificationPaymentError(c, err)
				return
			}
			data["replaced_order_no"] = order.OrderNo
			data["replaced_order_id"] = order.ID
			data["order_no"] = replacement.OrderNo
			data["order_id"] = replacement.ID
		default:
			certificationPaymentError(c, model.ErrCertificationPaymentReview)
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "ok", "data": data})
}

func certificationConsentRequired(c *gin.Context) {
	c.JSON(http.StatusConflict, gin.H{"code": 409, "msg": "订单或确认金额已失效，请刷新或升级小程序后重新确认费用", "data": gin.H{"state": "REVIEW", "reason": "consent_required"}})
}

func buildCertificationPaymentParams(c *gin.Context, cfg *config.Config, deps VirtualPayDeps, userID int64, code, orderNo, title string, applicationID, amountFen int64) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	code2Session := deps.Code2Session
	if code2Session == nil {
		code2Session = function.Code2SessionContext
	}
	session, err := code2Session(ctx, cfg.Wechat.AppID, cfg.Wechat.AppSecret, code)
	if err != nil {
		return nil, err
	}
	if session == nil || session.OpenID == "" {
		return nil, fmt.Errorf("获取支付身份失败，请重试")
	}
	if err := deps.CertificationModel.BindJSAPIPayer(userID, applicationID, orderNo, session.OpenID, amountFen); err != nil {
		return nil, err
	}
	wpCfg := wechatpay.Config{
		MchID:     cfg.WechatPay.MchID,
		APIv3Key:  cfg.WechatPay.APIv3Key,
		CertDir:   cfg.WechatPay.CertDir,
		NotifyURL: cfg.WechatPay.NotifyURL,
		Enabled:   cfg.WechatPay.Enabled,
	}
	desc := title + strconv.FormatInt(applicationID, 10)
	return wechatpay.JSAPIPrepay(ctx, cfg.Wechat.AppID, wpCfg, session.OpenID, amountFen, desc, orderNo)
}

func parseCertificationApplicationID(description string) int64 {
	const prefix = "certification:"
	if len(description) <= len(prefix) || description[:len(prefix)] != prefix {
		return 0
	}
	appID, err := strconv.ParseInt(description[len(prefix):], 10, 64)
	if err != nil {
		return 0
	}
	return appID
}

// maskRealName 对姓名进行中间脱敏，例如：张三丰 -> 张*丰，李四 -> 李*
func maskRealName(name string) string {
	rs := []rune(name)
	n := len(rs)
	if n <= 1 {
		return name
	}
	if n == 2 {
		return string(rs[0]) + "*"
	}
	masked := make([]rune, 0, n)
	masked = append(masked, rs[0])
	for i := 1; i < n-1; i++ {
		masked = append(masked, '*')
	}
	masked = append(masked, rs[n-1])
	return string(masked)
}

// maskIDCard 对身份证号进行中间脱敏，例如：110101199001011234 -> 1101****1234
func maskIDCard(id string) string {
	n := len(id)
	if n <= 8 {
		return id
	}
	prefix := id[:4]
	suffix := id[n-4:]
	return prefix + "****" + suffix
}
