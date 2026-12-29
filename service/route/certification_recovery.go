package route

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"service/model"
)

func recoveryRequest(c *gin.Context, body any, keys ...string) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
	if err != nil {
		return false
	}
	fields, err := model.DecodeIntentObject(raw)
	if err != nil || len(fields) != len(keys) {
		return false
	}
	for _, key := range keys {
		if fields[key] == nil {
			return false
		}
	}
	return json.Unmarshal(raw, body) == nil
}

func platformCertificationAdmin(c *gin.Context) bool {
	value, _ := c.Get("management.access")
	access, ok := value.(managementAccess)
	return ok && access.Enabled && access.Scope == "platform_admin" && GetUserID(c) > 0
}

func certificationRecoveryResponse(c *gin.Context, err error) {
	var conflict model.CertificationConflict
	switch {
	case err == nil:
		c.JSON(200, gin.H{"code": 0, "msg": "操作成功"})
	case errors.Is(err, model.ErrCertificationNotFound):
		c.JSON(404, gin.H{"code": 404, "msg": "申请不存在"})
	case errors.Is(err, model.ErrReverificationUnavailable):
		c.JSON(503, gin.H{"code": 503, "msg": model.ErrReverificationUnavailable.Error()})
	case errors.Is(err, model.ErrReverificationMismatch):
		c.JSON(400, gin.H{"code": 400, "msg": model.ErrReverificationMismatch.Error()})
	case errors.As(err, &conflict):
		c.JSON(409, gin.H{"code": 409, "msg": conflict.Error()})
	case errors.Is(err, model.ErrCertificationPaymentReview):
		c.JSON(409, gin.H{"code": 409, "msg": "请先核对原认证记录"})
	default:
		c.JSON(500, gin.H{"code": 500, "msg": "认证状态更新失败，请刷新核对"})
	}
}

func registerCertificationRefundResolution(r *gin.RouterGroup, m *model.CertificationApplicationModel) {
	r.POST("/certification-applications/:id/resolve-refund", func(c *gin.Context) {
		actor := GetUserID(c)
		if !platformCertificationAdmin(c) {
			c.JSON(403, gin.H{"code": 403, "msg": "需要平台管理员权限"})
			return
		}
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		var req struct {
			Note string `json:"resolution_note"`
		}
		if err != nil || id <= 0 || !recoveryRequest(c, &req, "resolution_note") || strings.TrimSpace(req.Note) == "" || utf8.RuneCountInString(req.Note) > 500 {
			c.JSON(400, gin.H{"code": 400, "msg": "请提供有效申请和不超过500字的复核意见"})
			return
		}
		certificationRecoveryResponse(c, m.ResolveRefund(id, actor, req.Note))
	})
}

func registerCertificationReverify(r *gin.RouterGroup, m *model.CertificationApplicationModel, verify func(context.Context, *model.CertificationApplication) (bool, string, error)) {
	r.POST("/certification/reverify", func(c *gin.Context) {
		session := GetTokenCodeSession(c)
		if session == nil || session.UserID <= 0 {
			c.JSON(401, gin.H{"code": 401, "msg": "未登录"})
			return
		}
		var req struct {
			ID      int64 `json:"application_id"`
			Consent bool  `json:"consent"`
		}
		if !recoveryRequest(c, &req, "application_id", "consent") || req.ID <= 0 || !req.Consent {
			c.JSON(400, gin.H{"code": 400, "msg": "请先确认重新核验原申请资料"})
			return
		}
		if m == nil || m.DB == nil {
			certificationRecoveryResponse(c, model.ErrReverificationUnavailable)
			return
		}
		var owner int64
		err := m.DB.QueryRowContext(c.Request.Context(), "SELECT user_id FROM certification_applications WHERE id=?", req.ID).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) || err == nil && owner != session.UserID {
			err = model.ErrCertificationNotFound
		}
		if err == nil {
			err = m.Reverify(c.Request.Context(), session.UserID, req.ID, verify)
		}
		certificationRecoveryResponse(c, err)
	})
}
