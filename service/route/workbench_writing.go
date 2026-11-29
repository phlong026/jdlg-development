package route

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"service/config"
	"service/model"
	"service/tracking"
)

type workbenchWritingQuote struct {
	Stones   int64 `json:"stones"`
	Included bool  `json:"included"`
}

type workbenchWritingRequest struct {
	ChatStreamRequest
	ExpectedStones *int64 `json:"expected_stones"`
}

// Workbench writing alone uses the active institution grant. The signed quote
// is rechecked before the shared wallet path, including changes in eligibility.
func registerWorkbenchWritingRoute(v1 *gin.RouterGroup, codes *model.CodeSessionRedisModel, users *model.UserModel, wallet *model.UserRedisModel, pricing *model.AIPricingModel, providers *model.AIAPIConfigModel, cfg *config.Config, tenant string) {
	g := v1.Group("/miniprogram/workbench/writing", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
		c.Next()
	}, TokenAuthRequired(codes), MiniprogramBannedBlock(users))
	resolve := func(c *gin.Context, legacy bool) (workbenchWritingQuote, error) {
		quote := workbenchWritingQuote{}
		if !workbenchEnabled() {
			return quote, &tracking.Error{Status: http.StatusForbidden, Message: "手机内容制作暂未开通"}
		}
		if users == nil || users.DB == nil {
			return quote, tracking.ErrUnavailable
		}
		ctx, actor := c.Request.Context(), GetTokenUserID(c)
		authorization, err := model.ResolveWorkbenchAuthorization(ctx, tracking.SourceReadDB(ctx, users.DB), actor, time.Now())
		if err != nil {
			return quote, tracking.ErrUnavailable
		}
		if !authorization.Allowed && (legacy || authorization.Status == "account_banned") {
			return quote, &tracking.Error{Status: http.StatusForbidden, Message: authorization.Message}
		}
		if _, err := loadMiniTrackingMaterialOwnerScope(ctx, users.DB, tenant, actor); err != nil {
			return quote, err
		}
		if authorization.Allowed {
			return workbenchWritingQuote{Included: true}, nil
		}
		if pricing != nil {
			if price, err := pricing.GetByScene("ai_chat_single"); err == nil && price.Stones > 0 {
				return workbenchWritingQuote{Stones: price.Stones}, nil
			}
		}
		return quote, &tracking.Error{Status: http.StatusServiceUnavailable, Message: "暂时无法获取 AI 写作报价，请稍后重试"}
	}
	g.GET("/quote", func(c *gin.Context) {
		quote, err := resolve(c, false)
		trackingResponse(c, quote, err)
	})
	g.POST("/stream", func(c *gin.Context) {
		var req workbenchWritingRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": FormatValidationError("参数错误: " + err.Error())})
			return
		}
		codeSession := chatStreamSession(c, req.ChatStreamRequest)
		if codeSession == nil {
			return
		}
		quote, err := resolve(c, req.ExpectedStones == nil)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		if req.ExpectedStones != nil && *req.ExpectedStones != quote.Stones {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusConflict, Message: "AI 写作报价已变化，请重新确认"})
			return
		}
		serveChatStream(c, req.ChatStreamRequest, codeSession, wallet, &model.AIPricing{Stones: quote.Stones}, providers, cfg)
	})
}
