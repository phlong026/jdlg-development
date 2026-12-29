package route

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sort"
	"strconv"
	"time"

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
	scope, _, err := loadMiniTrackingAccess(ctx, db, tenant, actor)
	return scope, err
}

func loadMiniTrackingAccess(ctx context.Context, db *sql.DB, tenant string, actor int64) (tracking.Scope, model.WorkbenchAuthorization, error) {
	scope := tracking.Scope{Tenant: tenant, Actor: actor, Owners: []string{}}
	if actor <= 0 {
		return scope, model.WorkbenchAuthorization{}, &tracking.Error{Status: 401, Message: "请先登录"}
	}
	if db == nil || tenant == "" {
		return scope, model.WorkbenchAuthorization{}, tracking.ErrUnavailable
	}
	authorization, err := model.ResolveWorkbenchAuthorization(ctx, tracking.SourceReadDB(ctx, db), actor, time.Now())
	if err != nil {
		return scope, model.WorkbenchAuthorization{}, tracking.ErrUnavailable
	}
	if !authorization.Allowed || authorization.OrganizationID <= 0 {
		return scope, model.WorkbenchAuthorization{}, &tracking.Error{Status: 403, Message: authorization.Message}
	}
	scope.OrganizationID = authorization.OrganizationID
	scope, err = loadMiniTrackingOwners(ctx, db, scope)
	return scope, authorization, err
}

func loadMiniTrackingOwners(ctx context.Context, db *sql.DB, scope tracking.Scope) (tracking.Scope, error) {
	actor, tenant := scope.Actor, scope.Tenant
	// The owner belongs to the material, not necessarily its sharer. Owners also
	// lists materials this actor only distributed, which stay limited to visits
	// through the actor's own shares. ContentOwners is narrower: the actor's own
	// owner plus explicit view grants, whose customer visits may be read however
	// they arrived. borrowed marks an owner found through the share records.
	// Member timestamps are DATETIME(3) written with CURRENT_TIMESTAMP.
	// Convert them in the database session to epoch ms. Tracking rows instead
	// store UTC wall time, independent of the driver's location.
	sharer := "u:" + strconv.FormatInt(actor, 10)
	rows, err := tracking.SourceReadDB(ctx, db).QueryContext(ctx, `SELECT t.owner_id, 0 AS borrowed, FALSE AS moved, NULL AS since_ms FROM tracking_access t JOIN users u ON u.id=t.user_id
        WHERE t.user_id=? AND t.tenant_id=? AND t.enabled=TRUE AND t.can_view=TRUE AND u.user_type='miniprogram' AND COALESCE(u.status,'active')='active' AND COALESCE(u.merge_status,'normal')<>'merged_source'
        UNION
        SELECT candidate.owner_id, 1 AS borrowed, history.moved, history.since_ms FROM users u CROSS JOIN (
            SELECT CONCAT('designer-', ?) AS owner_id, NULL AS issuer, NULL AS latest
            UNION ALL
            SELECT r.owner_id, JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.issuer_organization_id')) AS issuer,
                MAX(r.occurred_at) AS latest FROM tracking_records r WHERE r.tenant_id=? AND r.kind='share'
                AND (r.visitor_key=? OR (r.visitor_key='' AND JSON_UNQUOTE(JSON_EXTRACT(r.payload,'$.sharer_id'))=?))
            GROUP BY r.owner_id, issuer
        ) candidate
        CROSS JOIN (
            SELECT EXISTS(SELECT 1 FROM workbench_organization_members previous
                WHERE previous.user_id=wm.user_id AND previous.organization_id<>wm.organization_id) AS moved,
                GREATEST(o.starts_at_ms, CAST(NULLIF(UNIX_TIMESTAMP(GREATEST(wm.created_at,wm.updated_at)),0)*1000 AS SIGNED)) AS since_ms
            FROM workbench_organization_members wm JOIN workbench_organizations o ON o.id=wm.organization_id
            WHERE wm.user_id=? AND wm.organization_id=? AND wm.enabled=TRUE AND o.enabled=TRUE
        ) history
        WHERE u.id=? AND u.user_type='miniprogram' AND COALESCE(u.status,'active')='active' AND COALESCE(u.merge_status,'normal')<>'merged_source'
            AND (candidate.owner_id=CONCAT('designer-',u.id) OR candidate.issuer=? OR
                (candidate.issuer IS NULL AND NOT history.moved AND history.since_ms>0
                 AND candidate.latest>=TIMESTAMPADD(MICROSECOND,history.since_ms*1000,'1970-01-01 00:00:00')))
            AND NOT EXISTS (SELECT 1 FROM tracking_access denied WHERE denied.user_id=u.id
                AND denied.tenant_id=? AND denied.owner_id=candidate.owner_id
                AND (denied.enabled=FALSE OR denied.can_view=FALSE))`, actor, tenant, actor, tenant, sharer, sharer, actor, scope.OrganizationID, actor, strconv.FormatInt(scope.OrganizationID, 10), tenant)
	if err != nil {
		return scope, tracking.ErrUnavailable
	}
	defer rows.Close()
	own := "designer-" + strconv.FormatInt(actor, 10)
	seen, content := make(map[string]bool), make(map[string]bool)
	for rows.Next() {
		var owner string
		var borrowed, moved bool
		var since sql.NullInt64
		if rows.Scan(&owner, &borrowed, &moved, &since) != nil {
			return scope, tracking.ErrUnavailable
		}
		scope.MultipleOrganizations = scope.MultipleOrganizations || moved
		if since.Valid && since.Int64 > 0 {
			scope.LegacyShareSince = time.UnixMilli(since.Int64).UTC()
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

// Only the four list reads may carry the server's current grant. Other
// endpoints and existing clients keep their original response format.
func trackingMyList(c *gin.Context, svc *tracking.Service, scope tracking.Scope, f tracking.Filter, load tracking.MyListReader) {
	ctx := c.Request.Context()
	grant, requested := c.Get("tracking.my.authorization")
	if !requested {
		out, err := load(svc, ctx, scope, scope.Actor, f)
		trackingResponse(c, out, err)
		return
	}
	page, summary, err := svc.ReadMyDashboard(ctx, scope, f, load)
	compactDashboardList(&page)
	if summary != nil {
		compactDashboardList(summary)
	}
	trackingResponse(c, struct {
		tracking.List
		Authorization model.WorkbenchAuthorization `json:"workbench_authorization"`
		Summary       *tracking.List               `json:"initial_summary,omitempty"`
	}{page, grant.(model.WorkbenchAuthorization), summary}, err)
}

// The dashboard displays an intent label. Full rule thresholds and evidence
// stay on the existing detail and export endpoints.
type dashboardIntent struct {
	Level string `json:"level"`
}
type dashboardVisitor struct {
	Key      string          `json:"visitor_key"`
	Nickname string          `json:"nickname,omitempty"`
	Avatar   string          `json:"avatar_url,omitempty"`
	State    string          `json:"identity_state,omitempty"`
	Intent   dashboardIntent `json:"intent"`
}

func compactDashboardList(list *tracking.List) {
	switch items := list.Items.(type) {
	case []tracking.MyVisitFeedItem:
		type card struct {
			tracking.MyVisitFeedItem
			Visitor dashboardVisitor `json:"visitor"`
		}
		cards := make([]card, 0, len(items))
		for _, item := range items {
			v := item.Visitor
			cards = append(cards, card{item, dashboardVisitor{v.Key, v.Nickname, v.AvatarURL, v.State, dashboardIntent{v.Intent.Level}}})
		}
		list.Items = cards
	case []tracking.MyVisitor:
		type customer struct {
			tracking.MyVisitor
			Intent dashboardIntent `json:"intent"`
		}
		customers := make([]customer, 0, len(items))
		for _, item := range items {
			customers = append(customers, customer{item, dashboardIntent{item.Intent.Level}})
		}
		list.Items = customers
	}
}

func myVisitListHandler(svc *tracking.Service) gin.HandlerFunc {
	return func(c *gin.Context) {
		filter, err := trackingFilter(c)
		if err != nil {
			trackingResponse(c, nil, err)
			return
		}
		current := c.MustGet("tracking.my.scope").(tracking.Scope)
		filter.RecentOnly = c.Query("preview") == "1"
		filter.ReadPage = c.Query("read_page") == "1"
		filter.ReadSummary = c.Query("read_summary") == "1"
		trackingMyList(c, svc, current, filter, (*tracking.Service).MyVisitFeed)
	}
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
		visits.GET("", myVisitListHandler(svc))
		visitors := pub.Group("/my-visitors", TokenAuthRequired(codes), MiniprogramBannedBlock(users), miniTrackingMyScopeMiddleware(users.DB, svc.Config.Tenant))
		visitors.GET("", func(c *gin.Context) {
			filter, err := trackingFilter(c)
			if err != nil {
				trackingResponse(c, nil, err)
				return
			}
			current := c.MustGet("tracking.my.scope").(tracking.Scope)
			trackingMyList(c, svc, current, filter, (*tracking.Service).MyVisitors)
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
			presented, err := presentMyCustomerHandoff(c.Request.Context(), model.NewCustomerServiceModel(users.DB), current, out)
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
			trackingMyList(c, svc, current, filter, (*tracking.Service).MyContentStats)
		})
	}
}

func miniTrackingMyScopeMiddleware(db *sql.DB, tenant string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		scope, authorization, err := loadMiniTrackingAccess(c.Request.Context(), db, tenant, GetTokenUserID(c))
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
		if c.Query("with_authorization") == "1" {
			c.Set("tracking.my.authorization", authorization)
		}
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
		trackingMyList(c, svc, current, filter, (*tracking.Service).MyShares)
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
