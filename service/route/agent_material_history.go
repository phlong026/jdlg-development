package route

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"service/agent"
	"service/config"
	"service/contentstorage"
	"service/model"
)

const materialHistoryPrefix = "agent-material-history-v1"
const materialHistoryUnreservedStaleCode = 40917

type materialHistoryConfig struct {
	bucket, region string
	key            []byte
	maxCount       int
	maxBytes       int64
	write          bool
}

func getMaterialHistoryConfig(get func(string) string, cfg *config.Config) (materialHistoryConfig, bool) {
	var c materialHistoryConfig
	mode := get("AGENT_MATERIAL_HISTORY_MODE")
	if (mode != "read-only" && mode != "write") || cfg == nil {
		return c, false
	}
	c.bucket, c.region = get("AGENT_MATERIAL_HISTORY_BUCKET"), get("AGENT_MATERIAL_HISTORY_REGION")
	if c.bucket == "" || c.region == "" || c.bucket == cfg.COS.Bucket || c.bucket == get("CONTENT_MEDIA_COS_BUCKET") {
		return c, false
	}
	var err1, err2, err3 error
	c.key, err1 = hex.DecodeString(get("AGENT_MATERIAL_HISTORY_CURSOR_KEY"))
	c.maxCount, err2 = strconv.Atoi(get("AGENT_MATERIAL_HISTORY_VERSIONS_PER_OWNER"))
	c.maxBytes, err3 = strconv.ParseInt(get("AGENT_MATERIAL_HISTORY_BYTES_PER_OWNER"), 10, 64)
	c.write = mode == "write"
	return c, err1 == nil && err2 == nil && err3 == nil && len(c.key) == 32 && c.maxCount >= 1 && c.maxCount <= 64 &&
		c.maxBytes >= model.MaxMaterialPDFBytes && c.maxBytes <= 512<<20
}

func registerConfiguredMaterialHistory(group *gin.RouterGroup, checker *agent.MaterialChecker, users *model.UserModel, cfg *config.Config) {
	c, ok := getMaterialHistoryConfig(os.Getenv, cfg)
	if !ok || users == nil || users.DB == nil || c.write && !checker.CanPreview() {
		return
	}
	objects, err := contentstorage.NewCOSStore(&contentstorage.Config{Enabled: true, Bucket: c.bucket, Region: c.region, PrivatePrefix: materialHistoryPrefix, SecretID: cfg.COS.SecretID, SecretKey: cfg.COS.SecretKey})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	repo := model.NewMaterialHistoryModel(users.DB)
	if !repo.Ready(ctx) {
		return
	}
	h := agent.NewMaterialHistory(repo, checker, objects, func(ctx context.Context, uid int64) bool {
		profile, err := model.GetUserProfileByUserID(ctx, users.DB, uid)
		if err != nil || profile == nil || !profile.EnterpriseWechatVerified || !hasValidEnterpriseWechatContact(profile.EnterpriseWechatContact) {
			return false
		}
		var active bool
		return users.DB.QueryRowContext(ctx, "SELECT COALESCE(status, 'active')='active' FROM users WHERE id=?", uid).Scan(&active) == nil && active
	}, c.key, c.maxCount, c.maxBytes, c.write)
	if h != nil {
		registerAgentMaterialHistory(group, h, c.write)
	}
}

type materialHistoryAPI interface {
	List(context.Context, int64, string, string) (agent.MaterialVersionPage, error)
	Detail(context.Context, int64, string, uint32) (agent.MaterialVersionView, error)
	PDF(context.Context, int64, string, uint32) ([]byte, error)
	Save(context.Context, int64, string, []byte) (agent.MaterialVersionView, error)
}

func registerAgentMaterialHistory(group *gin.RouterGroup, h materialHistoryAPI, writes bool) {
	const path = "/conversations/:conversation_id/material-versions"
	limit := newAgentStreamLimiter(2, 1)
	with := func(deadline time.Duration, run func(*gin.Context, context.Context, int64, string)) gin.HandlerFunc {
		return func(c *gin.Context) {
			uid := agentAuthenticatedUser(c)
			if uid == 0 {
				return
			}
			if !limit.acquire(uid) {
				agentHTTPError(c, http.StatusTooManyRequests, "方案版本处理中，请稍后再试")
				return
			}
			defer limit.release(uid)
			ctx, cancel := context.WithTimeout(c.Request.Context(), deadline)
			defer cancel()
			run(c, ctx, uid, c.Param("conversation_id"))
		}
	}
	group.GET(path, with(8*time.Second, func(c *gin.Context, ctx context.Context, uid int64, conv string) {
		q, queryErr := url.ParseQuery(c.Request.URL.RawQuery)
		cursor, has := q["cursor"]
		if queryErr != nil || len(c.Request.URL.RawQuery) > 82 || (len(q) > 0 && (len(q) != 1 || !has || len(cursor) != 1 || len(cursor[0]) > 75)) {
			agentHTTPError(c, http.StatusBadRequest, "无效的翻页位置")
			return
		}
		data, err := h.List(ctx, uid, conv, q.Get("cursor"))
		if err != nil {
			materialHistoryFailure(c, err)
			return
		}
		data.CanSave = writes
		agentHTTPOK(c, data)
	}))
	group.GET(path+"/:version", with(8*time.Second, func(c *gin.Context, ctx context.Context, uid int64, conv string) {
		v, ok := materialHistoryVersion(c)
		if !ok {
			return
		}
		data, err := h.Detail(ctx, uid, conv, v)
		if err != nil {
			materialHistoryFailure(c, err)
			return
		}
		agentHTTPOK(c, data)
	}))
	group.GET(path+"/:version/pdf", with(20*time.Second, func(c *gin.Context, ctx context.Context, uid int64, conv string) {
		v, ok := materialHistoryVersion(c)
		if !ok {
			return
		}
		data, err := h.PDF(ctx, uid, conv, v)
		if err != nil {
			materialHistoryFailure(c, err)
			return
		}
		c.Header("Content-Disposition", `inline; filename="design.pdf"`)
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, "application/pdf", data)
	}))
	if writes {
		group.POST(path, with(75*time.Second, func(c *gin.Context, ctx context.Context, uid int64, conv string) {
			if c.ContentType() != "application/json" || c.Request.URL.RawQuery != "" {
				agentHTTPError(c, http.StatusBadRequest, "请明确保存范围")
				return
			}
			body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10))
			if err != nil {
				agentHTTPError(c, http.StatusRequestEntityTooLarge, "方案清单过大")
				return
			}
			data, err := h.Save(ctx, uid, conv, body)
			if err != nil {
				materialHistoryFailure(c, err)
				return
			}
			agentHTTPOK(c, data)
		}))
	}
}

func materialHistoryVersion(c *gin.Context) (uint32, bool) {
	raw := c.Param("version")
	n, err := strconv.ParseUint(raw, 10, 32)
	if err != nil || n == 0 || strconv.FormatUint(n, 10) != raw || c.Request.URL.RawQuery != "" {
		agentHTTPError(c, http.StatusBadRequest, "无效的方案版本")
		return 0, false
	}
	return uint32(n), true
}

func materialHistoryFailure(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrAgentRunNotFound):
		agentHTTPError(c, http.StatusNotFound, "方案版本不可用")
	case errors.Is(err, model.ErrAgentRunInvalid):
		agentHTTPError(c, http.StatusBadRequest, "请核对楼层、房间及对应图片")
	case errors.Is(err, agent.ErrMaterialArchiveSource):
		agentHTTPError(c, http.StatusConflict, "方案来源待核，暂不可查看 PDF")
	case errors.Is(err, model.ErrMaterialVersionStale):
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{"code": materialHistoryUnreservedStaleCode, "reason": "stale_unreserved", "msg": "本次未保存，方案已有新版"})
	case errors.Is(err, model.ErrMaterialVersionConflict):
		agentHTTPError(c, http.StatusConflict, "方案已更新或仍在保存，请核对现有版本")
	case errors.Is(err, model.ErrMaterialVersionQuota):
		agentHTTPError(c, http.StatusTooManyRequests, "达到当前保存数量或空间上限")
	default:
		agentHTTPError(c, http.StatusServiceUnavailable, "暂时无法读取或保存方案版本；如重试，请使用同一请求")
	}
}
