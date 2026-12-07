package route

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sort"
	"strconv"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

var errMySharesViewDenied = &tracking.Error{Status: 403, Message: "无本人分享记录查看权限"}

// loadMiniTrackingMyScope turns current mini-account grants into the owner
// boundary for the designer's customer views. An institution license opens the
// workbench; explicit view denials and the sharer boundary still constrain
// customer data.
func loadMiniTrackingMyScope(ctx context.Context, db *sql.DB, tenant string, actor int64) (tracking.Scope, error) {
	scope := tracking.Scope{Tenant: tenant, Actor: actor, Owners: []string{}}
	if actor <= 0 {
		return scope, &tracking.Error{Status: 401, Message: "请先登录"}
	}
	if db == nil || tenant == "" {
		return scope, tracking.ErrUnavailable
	}
	if err := requireMiniWorkbenchAuthorization(ctx, db, actor); err != nil {
		return scope, err
	}
	// The owner belongs to the material, not necessarily its sharer. Owners also
	// lists materials this actor only distributed, which stay limited to visits
	// through the actor's own shares. ContentOwners is narrower: the actor's own
	// owner plus explicit view grants, whose customer visits may be read however
	// they arrived. borrowed marks an owner found through the share records.
	sharer := "u:" + strconv.FormatInt(actor, 10)
	rows, err := tracking.SourceReadDB(ctx, db).QueryContext(ctx, `SELECT t.owner_id, 0 AS borrowed FROM tracking_access t JOIN users u ON u.id=t.user_id
        WHERE t.user_id=? AND t.tenant_id=? AND t.enabled=TRUE AND t.can_view=TRUE AND u.user_type='miniprogram' AND COALESCE(u.status,'active')='active' AND COALESCE(u.merge_status,'normal')<>'merged_source'
        UNION
        SELECT candidate.owner_id, 1 AS borrowed FROM users u CROSS JOIN (
            SELECT CONCAT('designer-', ?) AS owner_id
            UNION
            SELECT r.owner_id FROM tracking_records r WHERE r.tenant_id=? AND r.kind='share'
                AND (r.visitor_key=? OR (r.visitor_key='' AND JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.sharer_id'))=?))
        ) candidate
        WHERE u.id=? AND u.user_type='miniprogram' AND COALESCE(u.status,'active')='active' AND COALESCE(u.merge_status,'normal')<>'merged_source'
            AND NOT EXISTS (SELECT 1 FROM tracking_access denied WHERE denied.user_id=u.id
                AND denied.tenant_id=? AND denied.owner_id=candidate.owner_id
                AND (denied.enabled=FALSE OR denied.can_view=FALSE))`, actor, tenant, actor, tenant, sharer, sharer, actor, tenant)
	if err != nil {
		return scope, tracking.ErrUnavailable
	}
	defer rows.Close()
	own := "designer-" + strconv.FormatInt(actor, 10)
	seen, content := make(map[string]bool), make(map[string]bool)
	for rows.Next() {
		var owner string
		var borrowed bool
		if rows.Scan(&owner, &borrowed) != nil {
			return scope, tracking.ErrUnavailable
		}
		if owner == "" {
			continue
		}
		if !seen[owner] {
			seen[owner] = true
			scope.Owners = append(scope.Owners, owner)
		}
		if !borrowed || owner == own {
			content[owner] = true
		}
	}
	if rows.Err() != nil {
		return scope, tracking.ErrUnavailable
	}
	if len(scope.Owners) == 0 {
		return scope, errMySharesViewDenied
	}
	// Always concrete: an empty list must not fall back to Owners in the service.
	scope.ContentOwners = []string{}
	for owner := range content {
		scope.ContentOwners = append(scope.ContentOwners, owner)
	}
	sort.Strings(scope.ContentOwners)
	scope.View = true
	return scope, nil
}

// registerTrackingMyRoutes is intentionally separate from the shared tracking
// route registration. The leader can attach it after constructing svc:
// registerTrackingMyRoutes(pub, svc, users, codes).
func registerTrackingMyRoutes(pub *gin.RouterGroup, svc *tracking.Service, users *model.UserModel, codes *model.CodeSessionRedisModel) {
	my := pub.Group("/my-shares", TokenAuthRequired(codes), MiniprogramBannedBlock(users), miniTrackingMyScopeMiddleware(users.DB, svc.Config.Tenant))
	registerTrackingMyHandlers(my, svc)
	// 我的客户视图（客户榜/素材热度）：与分享记录同数据源（tracking_records），按访客/素材聚合。
	// 9.6 策略预留开关：默认关闭（不配置=不注册路由，保持历史行为），
	// 发布时在服务器 .env 配置 TRACKING_MY_CUSTOMER_VIEW_ENABLED=true 开启。
	if os.Getenv("TRACKING_MY_CUSTOMER_VIEW_ENABLED") == "true" {
		visits := pub.Group("/my-visits", TokenAuthRequired(codes), MiniprogramBannedBlock(users), miniTrackingMyScopeMiddleware(users.DB, svc.Config.Tenant))
		visits.GET("", func(c *gin.Context) {
			filter, err := trackingFilter(c)
			if err != nil {
				trackingResponse(c, nil, err)
				return
			}
			current := c.MustGet("tracking.my.scope").(tracking.Scope)
			out, err := svc.MyVisitFeed(c.Request.Context(), current, current.Actor, filter)
			trackingResponse(c, out, err)
		})
		visitors := pub.Group("/my-visitors", TokenAuthRequired(codes), MiniprogramBannedBlock(users), miniTrackingMyScopeMiddleware(users.DB, svc.Config.Tenant))
		visitors.GET("", func(c *gin.Context) {
			filter, err := trackingFilter(c)
			if err != nil {
				trackingResponse(c, nil, err)
				return
			}
			current := c.MustGet("tracking.my.scope").(tracking.Scope)
			out, err := svc.MyVisitors(c.Request.Context(), current, current.Actor, filter)
			trackingResponse(c, out, err)
		})
		visitors.GET("/project-customers", func(c *gin.Context) {
			filter, err := trackingFilter(c)
			if err != nil {
				trackingResponse(c, nil, err)
				return
			}
			current := c.MustGet("tracking.my.scope").(tracking.Scope)
			out, err := myProjectCustomerChoices(c.Request.Context(), svc, model.NewCustomerServiceModel(users.DB), current, filter)
			trackingResponse(c, out, err)
		})
		visitors.GET("/entries", func(c *gin.Context) {
			filter, err := trackingFilter(c)
			if err != nil {
				trackingResponse(c, nil, err)
				return
			}
			current := c.MustGet("tracking.my.scope").(tracking.Scope)
			out, err := svc.MyVisitorEntries(c.Request.Context(), current, current.Actor, filter)
			if err != nil {
				trackingResponse(c, nil, err)
				return
			}
			presented, err := presentMyCustomerHandoff(c.Request.Context(), model.NewCustomerServiceModel(users.DB), current, out, out.ShareGraphReachable)
			trackingResponse(c, presented, err)
		})
		stats := pub.Group("/my-content-stats", TokenAuthRequired(codes), MiniprogramBannedBlock(users), miniTrackingMyScopeMiddleware(users.DB, svc.Config.Tenant))
		stats.GET("", func(c *gin.Context) {
			filter, err := trackingFilter(c)
			if err != nil {
				trackingResponse(c, nil, err)
				return
			}
			filter.MaterialKind = c.Query("material_kind")
			current := c.MustGet("tracking.my.scope").(tracking.Scope)
			out, err := svc.MyContentStats(c.Request.Context(), current, current.Actor, filter)
			trackingResponse(c, out, err)
		})
	}
}

func miniTrackingMyScopeMiddleware(db *sql.DB, tenant string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		scope, err := loadMiniTrackingMyScope(c.Request.Context(), db, tenant, GetTokenUserID(c))
		// Capability discovery is a normal page load, not a visitor-data read.
		// Only an absent grant becomes false; authentication and storage errors remain errors.
		if errors.Is(err, errMySharesViewDenied) && c.Request.Method == "GET" && c.FullPath() == "/api/v1/miniprogram/tracking/my-shares/context" {
			trackingResponse(c, gin.H{"can_view": false, "owners": []string{}}, nil)
			c.Abort()
			return
		}
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		c.Set("tracking.my.scope", scope)
		c.Next()
	}
}

func registerTrackingMyHandlers(my *gin.RouterGroup, svc *tracking.Service) {
	scope := func(c *gin.Context) tracking.Scope {
		return c.MustGet("tracking.my.scope").(tracking.Scope)
	}
	my.GET("/context", func(c *gin.Context) {
		trackingResponse(c, gin.H{"can_view": true, "owners": scope(c).Owners}, nil)
	})
	my.GET("", func(c *gin.Context) {
		filter, err := trackingFilter(c)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		current := scope(c)
		out, err := svc.MyShares(c.Request.Context(), current, current.Actor, filter)
		trackingResponse(c, out, err)
	})
	my.DELETE("/:id", func(c *gin.Context) {
		current := scope(c)
		err := svc.DeleteMyShare(c.Request.Context(), current, current.Actor, c.Param("id"))
		trackingResponse(c, gin.H{"removed": true}, err)
	})
	my.GET("/:id/visits", func(c *gin.Context) {
		filter, err := trackingFilter(c)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		current := scope(c)
		out, err := svc.MyShareVisits(c.Request.Context(), current, current.Actor, c.Param("id"), filter)
		trackingResponse(c, out, err)
	})
}
