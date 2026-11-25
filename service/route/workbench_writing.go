package route

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"service/config"
	"service/model"
	"service/tracking"
)

// Workbench writing is included in an active institution grant. A separate
// authenticated route prevents the general chat or AI-video APIs from becoming
// free merely because a client sends a workbench flag.
func registerWorkbenchWritingRoute(v1 *gin.RouterGroup, codes *model.CodeSessionRedisModel, users *model.UserModel, wallet *model.UserRedisModel, pricing *model.AIPricingModel, providers *model.AIAPIConfigModel, cfg *config.Config, tenant string) {
	g := v1.Group("/miniprogram/workbench", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
		c.Next()
	}, TokenAuthRequired(codes), MiniprogramBannedBlock(users))
	g.POST("/writing/stream", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		if users == nil || users.DB == nil {
			trackingResponse(c, nil, tracking.ErrUnavailable)
			return
		}
		if _, err := loadMiniTrackingMaterialScope(c.Request.Context(), users.DB, tenant, GetTokenUserID(c)); err != nil {
			trackingResponse(c, nil, err)
			return
		}
		if !workbenchEnabled() {
			trackingResponse(c, nil, &tracking.Error{Status: http.StatusForbidden, Message: "手机内容制作暂未开通"})
			return
		}
		handleChatStreamWithEntitlement(c, wallet, pricing, providers, cfg, true)
	})
}
