package route

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"service/model"
)

// 指针区分显式免费和未提交价格。版本 0 仅用于尚无历史记录的价格。
type AIPricingRequest struct {
	Scene            string          `json:"scene" binding:"required,max=64"`
	Stones           *int64          `json:"stones" binding:"required,gte=0"`
	ExpectedRevision *int64          `json:"expected_revision,string" binding:"required,gte=0"`
	Create           bool            `json:"create"`
	ExtraConfig      json.RawMessage `json:"extra_config"`
	ConfigText       json.RawMessage `json:"extra_config_json"`
	Note             string          `json:"note" binding:"max=200"`
}

func pricingModelsReady(c *gin.Context, pricing *model.AIPricingModel, history *model.AIPricingVersionModel) bool {
	if pricing == nil || pricing.DB == nil || history == nil || history.DB != pricing.DB {
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": 503, "msg": "定价版本服务不可用，请稍后重试"})
		return false
	}
	return true
}

func registerAIPricingRoutes(ai *gin.RouterGroup, pricing *model.AIPricingModel, history *model.AIPricingVersionModel) {
	ai.GET("/pricing", func(c *gin.Context) {
		if !pricingModelsReady(c, pricing, history) {
			return
		}
		include := c.Query("include_config") == "1"
		if include {
			c.Header("Cache-Control", "no-store")
			if _, ok := pricingOperator(c); !ok {
				return
			}
			value, _ := c.Get("management.access")
			access, ok := value.(managementAccess)
			if !ok || !access.Enabled || access.Scope != "platform_admin" {
				c.JSON(http.StatusForbidden, gin.H{"code": 403, "msg": "需要平台管理权限"})
				return
			}
		}
		prices, err := pricing.ManagementSnapshots(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "获取定价版本失败，请稍后刷新"})
			return
		}
		if include {
			type configRow struct {
				model.AIPricingSnapshot
				Config *string `json:"extra_config,omitempty"`
			}
			rows := make([]configRow, len(prices))
			for i, p := range prices {
				rows[i].AIPricingSnapshot = p
				if p.ExtraConfig.Valid {
					rows[i].Config = &prices[i].ExtraConfig.String
				}
			}
			c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": rows})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": prices})
	})
	ai.POST("/pricing", func(c *gin.Context) {
		if !pricingModelsReady(c, pricing, history) {
			return
		}
		operator, ok := pricingOperator(c)
		if !ok {
			return
		}
		var req AIPricingRequest
		if err := bindPaymentJSON(c, &req); err != nil || strings.TrimSpace(req.Scene) != req.Scene {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "请检查计费场景、定价和版本，刷新页面后重新确认"})
			return
		}
		p := model.AIPricing{Scene: req.Scene, Stones: *req.Stones}
		raw := req.ExtraConfig
		if len(req.ConfigText) != 0 {
			var text string
			if len(raw) != 0 || json.Unmarshal(req.ConfigText, &text) != nil || text == "" {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "额外配置缺失或重复"})
				return
			}
			raw = []byte(text)
		}
		if len(raw) != 0 && (string(raw) != "null" || len(req.ConfigText) != 0) {
			// 验证对象后保留原始数字，避免先转 float64 再序列化丢失配置精度。
			if _, err := model.DecodeIntentObject(raw); err != nil || len(raw) > 65535 {
				c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "额外配置格式或长度无效"})
				return
			}
			p.ExtraConfig = sql.NullString{String: string(raw), Valid: true}
		}
		revision, err := pricing.SaveRevision(c.Request.Context(), p, *req.ExpectedRevision, req.Create, operator, strings.TrimSpace(req.Note))
		if err != nil {
			pricingSaveError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "保存成功", "data": gin.H{"revision": strconv.FormatInt(revision, 10)}})
	})
}
