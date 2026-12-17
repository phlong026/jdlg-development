package route

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"service/model"
)

// Only a public designer can be requested. Use the same eligibility as the
// public homepage; the admin summary never accepts a client-supplied name.
func lookupConsultationDesigner(ctx context.Context, db *sql.DB, id int64) (string, error) {
	visible, err := designerHomepageVisibleForReviews(ctx, id, model.NewUserModel(db), model.NewUserProfileModel(db), model.NewTemplateModel(db))
	if err != nil {
		return "", err
	}
	if !visible {
		return "", sql.ErrNoRows
	}
	var username, nickname string
	err = db.QueryRowContext(ctx, `SELECT COALESCE(u.username,''),COALESCE(p.nickname,'')
        FROM users u LEFT JOIN user_profiles p ON p.user_id=u.id
        WHERE u.id=? AND COALESCE(u.status,'active')='active'`, id).Scan(&username, &nickname)
	if err != nil {
		return "", err
	}
	return designerPublicDisplayName(username, nickname), nil
}

// Separate path: an older server must fail closed, never turn a designer
// request into an unrelated generic lead or reuse an earlier phone grant.
func registerDesignerConsultation(r *gin.RouterGroup,
	lookup func(context.Context, int64) (string, error),
	create func(context.Context, int64, int64, string) (int64, bool, error)) {
	r.POST("/customer-service/consultation-requests/designer", func(c *gin.Context) {
		session := GetTokenCodeSession(c)
		if session == nil || session.UserID <= 0 {
			c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "请先登录"})
			return
		}
		var req struct {
			DesignerID int64 `json:"designer_id"`
		}
		if c.ShouldBindJSON(&req) != nil || req.DesignerID <= 0 || req.DesignerID == session.UserID {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "msg": "请选择有效的设计师"})
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		name, err := lookup(ctx, req.DesignerID)
		var id int64
		var existed bool
		if err == nil {
			id, existed, err = create(ctx, session.UserID, req.DesignerID, name)
		}
		if errors.Is(err, sql.ErrNoRows) {
			c.JSON(http.StatusNotFound, gin.H{"code": 404, "msg": "该设计师暂不可对接"})
			return
		}
		if err != nil || id <= 0 {
			c.JSON(http.StatusServiceUnavailable, gin.H{"code": 503, "msg": "提交未确认，请稍后重试"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{"id": id, "designer_id": req.DesignerID, "existed": existed}})
	})
}
