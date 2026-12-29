package route

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"service/config"
	"service/model"
)

// 后台定价配置管理（定价配置化 P1）。
//
// 可调边界（安全约束，详见 model/pricing_config.go）：
//   - 充值档位金额列表可配，灵石数由系统按兑换比例折算（微信代币模式约束）
//   - 认证道具价格可配（道具模式纯本地定价）
//   - 兑换比例只读展示：必须与微信 mp 后台「代币兑换比例」一致，改它需两边同步，
//     后台不提供修改入口，避免标价与实付不符
//   - 修订和操作人随定价在同一事务写入，保留原有管理端操作审计

func pricingOperator(c *gin.Context) (string, bool) {
	operator := strings.TrimSpace(GetUsername(c))
	if GetUserID(c) <= 0 || operator == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "无法确认操作人，请重新登录"})
		return "", false
	}
	return operator, true
}

func pricingSaveError(c *gin.Context, err error) {
	if errors.Is(err, model.ErrPricingRevisionConflict) {
		c.JSON(http.StatusConflict, gin.H{"code": 409, "msg": model.ErrPricingRevisionConflict.Error()})
		return
	}
	log.Printf("[定价] 保存或校验版本失败，需核对最新记录，错误类型 %T", err)
	c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "定价保存未确认，请刷新并核对版本记录"})
}

// RegisterPricingManagementRoutes 注册定价配置管理路由。
func RegisterPricingManagementRoutes(r *gin.RouterGroup, pricingModel *model.PricingConfigModel, cfg *config.Config) {
	group := r.Group("/pricing")

	// 读取生效配置：后台配置过返回 db 来源，否则返回默认值并标记 default
	group.GET("", func(c *gin.Context) {
		if pricingModel == nil {
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "定价配置服务不可用"})
			return
		}
		data, revision, err := pricingModel.ManagementSnapshot(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "读取定价配置失败，请稍后刷新"})
			return
		}
		source := "default"
		if data == nil {
			data = defaultPricingData(cfg)
		} else {
			source = "db"
		}
		ratio := cfg.VirtualPay.CoinRatio
		if ratio <= 0 {
			ratio = 10
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{
			"source":          source,
			"revision":        strconv.FormatInt(revision, 10),
			"coin_ratio":      ratio,
			"recharge_plans":  data.RechargePlans,
			"cert_prices":     data.CertPrices,
			"cert_title_map":  map[string]string{"cert_designer": "设计师认证", "cert_enterprise": "企业认证"},
			"membership_note": "会员匹配按「会员计划」里的充值金额精确匹配；调整档位金额后请到「会员计划」同步调整对应金额档",
		}})
	})

	// 保存配置：继续校验白名单、整数元、数量上限，旧版本必须重新确认。
	group.PUT("", func(c *gin.Context) {
		if pricingModel == nil {
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "定价配置服务不可用"})
			return
		}
		operator, ok := pricingOperator(c)
		if !ok {
			return
		}
		var req struct {
			model.PricingData
			ExpectedRevision *int64 `json:"expected_revision,string" binding:"required,gte=0"`
		}
		if err := bindPaymentJSON(c, &req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "定价参数或版本无效，请刷新后重新确认"})
			return
		}
		if err := model.ValidatePricingData(&req.PricingData); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": err.Error()})
			return
		}
		revision, err := pricingModel.SaveRevision(c.Request.Context(), &req.PricingData, *req.ExpectedRevision, operator)
		if err != nil {
			pricingSaveError(c, err)
			return
		}
		// 返回本次实际提交的内容。提交后再次查询可能读到另一位运营的新修订。
		c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{
			"source":         "db",
			"revision":       strconv.FormatInt(revision, 10),
			"recharge_plans": req.RechargePlans,
			"cert_prices":    req.CertPrices,
		}})
	})
}

// defaultPricingData 默认定价（与 getRechargePlanItems 硬编码档位、env 认证价一致），
// 供"未配置过"时的展示与前端初始值。
func defaultPricingData(cfg *config.Config) *model.PricingData {
	items := getRechargePlanItems()
	plans := make([]model.PricingRechargePlan, 0, len(items))
	for _, item := range items {
		plans = append(plans, model.PricingRechargePlan{
			Type:        item.Type,
			Title:       item.Title,
			AmountFen:   item.AmountFen,
			Recommended: item.Recommended,
		})
	}
	return &model.PricingData{
		RechargePlans: plans,
		CertPrices: []model.PricingCertPrice{
			{ProductID: "cert_designer", PriceFen: cfg.VirtualPay.CertDesignerFen},
			{ProductID: "cert_enterprise", PriceFen: cfg.VirtualPay.CertEnterpriseFen},
		},
	}
}

// resolveCertPriceOverrides 从定价配置取认证道具价格覆盖表；未配置返回 nil。
func resolveCertPriceOverrides(pricingModel *model.PricingConfigModel) (map[string]int64, error) {
	if pricingModel == nil {
		return nil, nil
	}
	data, err := pricingModel.Get()
	if err != nil || data == nil {
		return nil, err
	}
	overrides := make(map[string]int64, len(data.CertPrices))
	for _, cert := range data.CertPrices {
		if _, allowed := virtualpayCertProducts[cert.ProductID]; allowed && cert.PriceFen > 0 {
			overrides[cert.ProductID] = cert.PriceFen
		}
	}
	if len(overrides) == 0 {
		return nil, nil
	}
	return overrides, nil
}

// resolveRechargePlanItems 档位下发：优先后台配置（灵石按比例折算），未配置回退硬编码默认。
func resolveRechargePlanItems(pricingModel *model.PricingConfigModel, cfg *config.Config) []RechargePlanItem {
	ratio := cfg.VirtualPay.CoinRatio
	if ratio <= 0 {
		ratio = 10
	}
	if pricingModel != nil {
		if data, err := pricingModel.Get(); err == nil && data != nil && len(data.RechargePlans) > 0 {
			items := make([]RechargePlanItem, 0, len(data.RechargePlans))
			for i, plan := range data.RechargePlans {
				planType := plan.Type
				if planType == "" {
					planType = "plan_" + strconv.Itoa(i+1)
				}
				stones := plan.AmountFen * ratio / 100
				items = append(items, RechargePlanItem{
					Type:        planType,
					Title:       plan.Title,
					Amount:      plan.AmountFen / 100,
					AmountFen:   plan.AmountFen,
					AmountText:  strconv.FormatInt(plan.AmountFen/100, 10),
					Stones:      stones,
					StonesText:  strconv.FormatInt(stones, 10) + "灵石",
					Recommended: plan.Recommended,
				})
			}
			return items
		}
	}
	return getRechargePlanItems()
}
