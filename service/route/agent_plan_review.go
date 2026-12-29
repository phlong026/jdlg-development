package route

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/gin-gonic/gin"
	"service/agent"
	"service/model"
)

type designArchive interface {
	Write(context.Context, io.Writer, int64, string, string) error
}

func planFailure(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrAgentRunInvalid), errors.Is(err, model.ErrAgentTaskInvalid):
		agentHTTPError(c, 400, "请检查楼层、房间、范围和风格，已完成的图片不能直接修改")
	case errors.Is(err, model.ErrAgentRunConflict):
		agentHTTPError(c, 409, "清单已变化或任务尚未就绪，请刷新后重新核对")
	case errors.Is(err, agent.ErrPackageLimit):
		agentHTTPError(c, 413, "整套文件较大，请按楼层分别下载")
	default:
		agentRunFailure(c, err)
	}
}

func registerAgentPlanRoutes(group *gin.RouterGroup, plan agent.PlanReviewService, archive designArchive, authorized func(context.Context, int64) bool) {
	limit := newAgentStreamLimiter(3, 1)
	const root = "/runs/:task_no/design-plan"
	group.GET(root, func(c *gin.Context) {
		owner := agentAuthenticatedUser(c)
		if owner == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		form, err := plan.Read(ctx, owner, c.Param("task_no"))
		if err != nil {
			planFailure(c, err)
			return
		}
		agentHTTPOK(c, form)
	})
	group.PUT(root, func(c *gin.Context) {
		owner := agentAuthenticatedUser(c)
		if owner == 0 {
			return
		}
		var form agent.PlanReview
		decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, agentAuthBodyLimit))
		decoder.DisallowUnknownFields()
		if c.ContentType() != "application/json" || decoder.Decode(&form) != nil || decoder.Decode(new(any)) != io.EOF {
			agentHTTPError(c, 400, "核对清单无效，请检查后重试")
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
		defer cancel()
		if err := plan.Save(ctx, owner, c.Param("task_no"), form); err != nil {
			planFailure(c, err)
			return
		}
		agentHTTPOK(c, gin.H{"saved": true})
	})
	group.GET(root+"/:page", func(c *gin.Context) {
		owner := agentAuthenticatedUser(c)
		if owner == 0 {
			return
		}
		if !limit.acquire(owner) {
			agentHTTPError(c, 429, "图纸读取中，请稍后重试")
			return
		}
		defer limit.release(owner)
		ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
		defer cancel()
		data, mime, err := plan.Preview(ctx, owner, c.Param("task_no"), c.Param("page"))
		if err != nil {
			planFailure(c, err)
			return
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(200, mime, data)
	})
	packages := newAgentStreamLimiter(2, 1)
	group.GET("/runs/:task_no/deliverables", func(c *gin.Context) {
		owner := agentAuthenticatedUser(c)
		if owner == 0 {
			return
		}
		if !packages.acquire(owner) {
			agentHTTPError(c, 429, "正在打包，请稍后重试")
			return
		}
		defer packages.release(owner)
		ctx, cancel := context.WithTimeout(c.Request.Context(), 100*time.Second)
		defer cancel()
		if !authorized(ctx, owner) {
			agentHTTPError(c, 403, "请先验证手机号并确认账号状态")
			return
		}
		file, err := os.CreateTemp("", "agent-delivery-*.zip")
		if err != nil {
			planFailure(c, err)
			return
		}
		defer func() {
			if err := file.Close(); err != nil {
				log.Printf("[甲第助手] 关闭临时包失败 type=%T", err)
			}
			if err := os.Remove(file.Name()); err != nil {
				log.Printf("[甲第助手] 删除临时包失败 type=%T", err)
			}
		}()
		if err := archive.Write(ctx, file, owner, c.Param("task_no"), c.Query("page")); err != nil {
			planFailure(c, err)
			return
		}
		if !authorized(ctx, owner) || ctx.Err() != nil {
			agentHTTPError(c, 403, "请重新验证账号")
			return
		}
		size, err := file.Seek(0, io.SeekCurrent)
		if err != nil || size <= 0 {
			planFailure(c, agent.ErrUnavailable)
			return
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			planFailure(c, err)
			return
		}
		c.Header("Content-Disposition", `attachment; filename="jiadi-design.zip"`)
		c.Header("X-Content-Type-Options", "nosniff")
		c.DataFromReader(200, size, "application/zip", file, nil)
	})
}
