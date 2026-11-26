package route

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

// 工作台授权是入口门禁；原有显式 owner 权限与个人数据归属仍独立校验。
// 机构授权不授予其他同事的数据，也不依赖设计师认证身份。
func loadMiniTrackingMaterialScope(ctx context.Context, db *sql.DB, tenant string, actor int64) (tracking.Scope, error) {
	empty := tracking.Scope{Tenant: tenant, Actor: actor, Owners: []string{}}
	if tenant == "" {
		return empty, tracking.ErrUnavailable
	}
	if err := requireMiniWorkbenchAuthorization(ctx, db, actor); err != nil {
		return empty, err
	}
	return loadMiniTrackingMaterialOwnerScope(ctx, db, tenant, actor)
}

// Ownership remains distinct from the right to use the creator workbench. Public
// recipients still use their existing share token/member/author-account checks;
// expiring an institution license must not invalidate previously delivered work.
// Never use this ownership-only helper as creator route middleware.
func loadMiniTrackingMaterialOwnerScope(ctx context.Context, db *sql.DB, tenant string, actor int64) (tracking.Scope, error) {
	scope := tracking.Scope{Tenant: tenant, Actor: actor, Owners: []string{}}
	if actor <= 0 {
		return scope, &tracking.Error{Status: 401, Message: "请先登录"}
	}
	if db == nil || tenant == "" {
		return scope, tracking.ErrUnavailable
	}
	// 继续复用调用方事务，保留已有 owner 授权。个人空间沿用历史名称。
	rows, err := tracking.SourceReadDB(ctx, db).QueryContext(ctx, `SELECT t.owner_id FROM tracking_access t JOIN users u ON u.id=t.user_id
		WHERE t.user_id=? AND t.tenant_id=? AND t.enabled=TRUE AND t.can_manage=TRUE AND u.user_type='miniprogram' AND COALESCE(u.status,'active')='active' AND COALESCE(u.merge_status,'normal')<>'merged_source'
		UNION
		SELECT CONCAT('designer-', u.id) AS owner_id FROM users u
		WHERE u.id=? AND u.user_type='miniprogram' AND COALESCE(u.status,'active')='active' AND COALESCE(u.merge_status,'normal')<>'merged_source'
        AND NOT EXISTS (SELECT 1 FROM tracking_access denied WHERE denied.user_id=u.id
            AND denied.tenant_id=? AND denied.owner_id=CONCAT('designer-',u.id)
            AND (denied.enabled=FALSE OR denied.can_manage=FALSE))`, actor, tenant, actor, tenant)
	if err != nil {
		return scope, tracking.ErrUnavailable
	}
	defer rows.Close()
	seen := make(map[string]bool)
	for rows.Next() {
		var owner string
		if rows.Scan(&owner) != nil {
			return scope, tracking.ErrUnavailable
		}
		if owner != "" && !seen[owner] {
			seen[owner] = true
			scope.Owners = append(scope.Owners, owner)
		}
	}
	if rows.Err() != nil {
		return scope, tracking.ErrUnavailable
	}
	if len(scope.Owners) == 0 {
		return scope, &tracking.Error{Status: 403, Message: "无素材分享权限"}
	}
	scope.Manage = true
	return scope, nil
}
func registerTrackingMaterialRoutes(pub *gin.RouterGroup, svc *tracking.Service, users *model.UserModel, codes *model.CodeSessionRedisModel) {
	svc.IsContentOperator = func(ctx context.Context, account int64, owner string) (bool, error) {
		scope, err := loadMiniTrackingMaterialOwnerScope(ctx, users.DB, svc.Config.Tenant, account)
		var denied *tracking.Error
		if errors.As(err, &denied) && (denied.Status == 401 || denied.Status == 403) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return owner != "" && scope.Manage && scope.Allows(owner), nil
	}
	materials := pub.Group("/materials", TokenAuthRequired(codes), MiniprogramBannedBlock(users), func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		scope, err := loadMiniTrackingMaterialScope(c.Request.Context(), users.DB, svc.Config.Tenant, GetTokenUserID(c))
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		c.Set("tracking.material.scope", scope)
		c.Next()
	})
	materials.GET("", func(c *gin.Context) {
		limit, _ := strconv.Atoi(c.Query("limit"))
		out, err := svc.PublishedMaterials(c.Request.Context(), c.MustGet("tracking.material.scope").(tracking.Scope), c.Query("cursor"), limit)
		trackingResponse(c, out, err)
	})
	materials.GET("/:id/versions/:version", func(c *gin.Context) {
		version, _ := strconv.Atoi(c.Param("version"))
		out, err := svc.OpenPublishedMaterial(c.Request.Context(), c.MustGet("tracking.material.scope").(tracking.Scope), c.Param("id"), version)
		trackingResponse(c, out, err)
	})
}
