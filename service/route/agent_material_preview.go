package route

import (
	"context"
	"errors"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"os"
	"service/agent"
	"service/component"
	"service/model"
	"strconv"
	"time"
)

type materialPreviewAPI interface {
	Preview(context.Context, int64, string, []byte) ([]byte, error)
}

func registerConfiguredMaterialPreview(group *gin.RouterGroup, service *agent.MaterialChecker, limit *agentStreamLimiter, users *model.UserModel) {
	if users == nil || users.DB == nil || !service.EnablePreview(os.Getenv("REPORT_PDF_PYTHON"), os.Getenv("AGENT_MATERIAL_PDF_SCRIPT"), os.Getenv("REPORT_PDF_FONT"), os.Getenv("AGENT_MATERIAL_PDF_KEY")) {
		return
	}
	registerAgentPreviewRoute(group, service, limit, agentDownloadAuthorized(users))
}

func agentDownloadAuthorized(users *model.UserModel) func(context.Context, int64) bool {
	return func(ctx context.Context, uid int64) bool {
		if users == nil || users.DB == nil {
			return false
		}
		// Match original image download eligibility without creating a profile.
		profile, err := model.GetUserProfileByUserID(ctx, users.DB, uid)
		if err != nil || profile == nil || !profile.EnterpriseWechatVerified || !hasValidEnterpriseWechatContact(profile.EnterpriseWechatContact) {
			return false
		}
		var active bool
		return users.DB.QueryRowContext(ctx, "SELECT COALESCE(status, 'active')='active' FROM users WHERE id=?", uid).Scan(&active) == nil && active
	}
}

func registerAgentPreviewRoute(group *gin.RouterGroup, service materialPreviewAPI, limit *agentStreamLimiter, authorized func(context.Context, int64) bool) {
	rendering := newAgentStreamLimiter(1, 1)
	group.POST("/conversations/:conversation_id/preview-materials", func(c *gin.Context) {
		uid := agentAuthenticatedUser(c)
		if uid == 0 {
			return
		}
		if c.ContentType() != "application/json" || c.Request.URL.RawQuery != "" {
			agentHTTPError(c, http.StatusBadRequest, "请检查清单")
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10))
		if err != nil {
			agentHTTPError(c, http.StatusRequestEntityTooLarge, "清单过大")
			return
		}
		if !limit.acquire(uid) {
			agentHTTPError(c, http.StatusTooManyRequests, "正在核对资料，请稍后再试")
			return
		}
		defer limit.release(uid)
		if !rendering.acquire(uid) {
			agentHTTPError(c, http.StatusTooManyRequests, "预览忙，请稍后再试")
			return
		}
		defer rendering.release(uid)
		ctx, cancel := context.WithTimeout(c.Request.Context(), 40*time.Second)
		defer cancel()
		if !authorized(ctx, uid) {
			agentHTTPError(c, http.StatusForbidden, "请确认账号状态和手机号验证")
			return
		}
		pdf, err := service.Preview(ctx, uid, c.Param("conversation_id"), body)
		if errors.Is(err, model.ErrAgentRunInvalid) || errors.Is(err, model.ErrAgentRunNotFound) {
			agentHTTPError(c, http.StatusConflict, "请重新核对所选图片和名称")
			return
		}
		var issue *component.MaterialPreviewTextError
		if errors.As(err, &issue) && issue.Slot >= 1 && issue.Slot <= model.MaxMaterialSlots && (issue.Field == "title" || issue.Field == "note") {
			if !authorized(ctx, uid) || ctx.Err() != nil {
				agentHTTPError(c, http.StatusForbidden, "请确认账号状态和手机号验证")
				return
			}
			c.Header("X-Agent-Preview-Text", strconv.Itoa(issue.Slot)+":"+issue.Field)
			agentHTTPError(c, http.StatusUnprocessableEntity, "图册文字含当前字体不支持的字符")
			return
		}
		if err != nil || ctx.Err() != nil || len(pdf) == 0 {
			agentHTTPError(c, http.StatusServiceUnavailable, "临时预览暂不可用")
			return
		}
		if !authorized(ctx, uid) || ctx.Err() != nil {
			agentHTTPError(c, http.StatusForbidden, "请确认账号状态和手机号验证")
			return
		}
		c.Header("Content-Disposition", `inline; filename="preview.pdf"`)
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, "application/pdf", pdf)
	})
}
