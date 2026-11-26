package route

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"service/model"
	"service/tracking"
)

// All creator-facing workbench routes share this live authorization check. It
// borrows a tracking transaction when called by protected content operations.
func requireMiniWorkbenchAuthorization(ctx context.Context, db *sql.DB, actor int64) error {
	if actor <= 0 {
		return &tracking.Error{Status: 401, Message: "请先登录"}
	}
	if db == nil {
		return tracking.ErrUnavailable
	}
	authorization, err := model.ResolveWorkbenchAuthorization(ctx, tracking.SourceReadDB(ctx, db), actor, time.Now())
	if err != nil {
		return tracking.ErrUnavailable
	}
	if !authorization.Allowed {
		return &tracking.Error{Status: 403, Message: authorization.Message}
	}
	return nil
}

func RegisterMiniWorkbenchAuthorizationRoutes(v1 *gin.RouterGroup, users *model.UserModel, codes *model.CodeSessionRedisModel) {
	v1.GET("/miniprogram/workbench-authorization", TokenAuthRequired(codes), func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		if users == nil || users.DB == nil {
			workbenchAPIError(c, 503, "工作台授权服务暂不可用")
			return
		}
		value, err := model.ResolveWorkbenchAuthorization(c.Request.Context(), users.DB, GetTokenUserID(c), time.Now())
		if err != nil {
			workbenchAPIError(c, 503, "工作台授权服务暂不可用")
			return
		}
		workbenchAPIOK(c, value)
	})
}

func workbenchAPIOK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": data})
}
func workbenchAPIError(c *gin.Context, status int, message string) {
	c.AbortWithStatusJSON(status, gin.H{"code": status, "msg": message})
}
func workbenchModelError(c *gin.Context, err error) {
	var invalid *model.WorkbenchValidationError
	switch {
	case errors.As(err, &invalid):
		workbenchAPIError(c, 400, invalid.Error())
	case errors.Is(err, model.ErrWorkbenchOrganizationNotFound), errors.Is(err, model.ErrWorkbenchMemberNotFound):
		workbenchAPIError(c, 404, err.Error())
	case errors.Is(err, model.ErrWorkbenchSeatLimit), errors.Is(err, model.ErrWorkbenchOtherOrganization),
		errors.Is(err, model.ErrWorkbenchCapacityChanged), errors.Is(err, model.ErrWorkbenchCapacityBelowUsed),
		errors.Is(err, model.ErrWorkbenchUnlimitedCapacity):
		workbenchAPIError(c, 409, err.Error())
	case errors.Is(err, model.ErrWorkbenchUserUnavailable):
		workbenchAPIError(c, 400, err.Error())
	default:
		log.Printf("[workbench-authorization] operation=%s method=%s: %v", c.FullPath(), c.Request.Method, err)
		workbenchAPIError(c, 503, "机构授权操作失败，请刷新后重试")
	}
}
func workbenchPathID(c *gin.Context, key string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(key), 10, 64)
	if err != nil || id <= 0 {
		workbenchAPIError(c, 400, "无效的 ID")
		return 0, false
	}
	return id, true
}
func workbenchBind(c *gin.Context, v any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		workbenchAPIError(c, 400, "请求参数不正确")
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		workbenchAPIError(c, 400, "请求参数不正确")
		return false
	}
	return true
}

type workbenchOrganizationInput struct {
	Name      *string    `json:"name"`
	Enabled   *bool      `json:"enabled"`
	StartsAt  *time.Time `json:"starts_at"`
	ExpiresAt *time.Time `json:"expires_at"`
	Note      *string    `json:"note"`
}

func (input workbenchOrganizationInput) apply(o *model.WorkbenchOrganization) {
	if input.Name != nil {
		o.Name = *input.Name
	}
	if input.Enabled != nil {
		o.Enabled = *input.Enabled
	}
	if input.StartsAt != nil {
		o.StartsAt = *input.StartsAt
	}
	if input.ExpiresAt != nil {
		o.ExpiresAt = *input.ExpiresAt
	}
	if input.Note != nil {
		o.Note = *input.Note
	}
}

// The caller attaches AuthRequired, ManagementAccessRequired and the existing
// ManagementAuditRecorder. These endpoints are not part of the CRM-only allowlist.
func RegisterWorkbenchOrganizationRoutes(r *gin.RouterGroup, m *model.WorkbenchOrganizationModel) {
	ready := func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		if m == nil || m.DB == nil {
			workbenchAPIError(c, 503, "机构授权服务暂不可用")
			return
		}
		c.Next()
	}
	organizations := r.Group("/workbench-organizations", ready)
	organizations.GET("", func(c *gin.Context) {
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		if page < 1 {
			page = 1
		}
		size, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
		size = clampManagementPageSize(size)
		status := strings.TrimSpace(c.Query("status"))
		switch status {
		case "", "all", "active", "not_started", "expired", "disabled":
		default:
			workbenchAPIError(c, 400, "无效的机构状态")
			return
		}
		items, total, err := m.List(c.Request.Context(), c.Query("keyword"), status, size, (page-1)*size)
		if err != nil {
			workbenchModelError(c, err)
			return
		}
		workbenchAPIOK(c, gin.H{"list": items, "total": total, "page": page, "page_size": size})
	})
	organizations.POST("", func(c *gin.Context) {
		var input workbenchOrganizationInput
		if !workbenchBind(c, &input) {
			return
		}
		item := model.WorkbenchOrganization{Enabled: true}
		input.apply(&item)
		if err := model.ValidateWorkbenchOrganization(&item); err != nil {
			workbenchAPIError(c, 400, err.Error())
			return
		}
		if err := m.Create(c.Request.Context(), &item); err != nil {
			workbenchModelError(c, err)
			return
		}
		c.Set("management.audit.target_type", "workbench_organization_create")
		c.Set("management.audit.target_id", strconv.FormatInt(item.ID, 10))
		created, err := m.Get(c.Request.Context(), item.ID)
		if err != nil {
			workbenchModelError(c, err)
			return
		}
		workbenchAPIOK(c, created)
	})
	organizations.GET("/:id", func(c *gin.Context) {
		id, ok := workbenchPathID(c, "id")
		if !ok {
			return
		}
		item, err := m.Get(c.Request.Context(), id)
		if err != nil {
			workbenchModelError(c, err)
			return
		}
		members, err := m.Members(c.Request.Context(), item)
		if err != nil {
			workbenchModelError(c, err)
			return
		}
		changes, err := m.RecentSeatChanges(c.Request.Context(), id)
		if err != nil {
			workbenchModelError(c, err)
			return
		}
		workbenchAPIOK(c, gin.H{"organization": item, "members": members, "seat_changes": changes})
	})
	organizations.PATCH("/:id", func(c *gin.Context) {
		id, ok := workbenchPathID(c, "id")
		if !ok {
			return
		}
		var input model.WorkbenchOrganizationPatch
		if !workbenchBind(c, &input) {
			return
		}
		item, err := m.Patch(c.Request.Context(), id, input)
		if err != nil {
			workbenchModelError(c, err)
			return
		}
		action := "workbench_organization_update"
		if input.Enabled != nil {
			if *input.Enabled {
				action = "workbench_organization_enable"
			} else {
				action = "workbench_organization_disable"
			}
		}
		c.Set("management.audit.target_type", action)
		c.Set("management.audit.target_id", strconv.FormatInt(id, 10))
		workbenchAPIOK(c, item)
	})
	organizations.PATCH("/:id/purchased-seats", func(c *gin.Context) {
		id, ok := workbenchPathID(c, "id")
		if !ok {
			return
		}
		var input struct {
			Purchased *int `json:"purchased_seats"`
			Expected  *int `json:"expected_purchased_seats"`
		}
		if !workbenchBind(c, &input) {
			return
		}
		if input.Purchased == nil || input.Expected == nil {
			workbenchAPIError(c, 400, "请提供当前和调整后的加购名额")
			return
		}
		operator := GetUserID(c)
		if operator <= 0 {
			workbenchAPIError(c, 401, "请先登录管理后台")
			return
		}
		value, _ := c.Get("management.access")
		access, ok := value.(managementAccess)
		if !ok || !access.Enabled || access.Scope != "platform_admin" {
			workbenchAPIError(c, 403, "仅平台管理员可以修改账号上限")
			return
		}
		c.Set("management.audit.target_type", "workbench_organization_purchased_seats")
		c.Set("management.audit.target_id", strconv.FormatInt(id, 10))
		item, err := m.UpdatePurchasedSeats(c.Request.Context(), id, operator, *input.Expected, *input.Purchased)
		if err != nil {
			workbenchModelError(c, err)
			return
		}
		workbenchAPIOK(c, item)
	})
	memberResponse := func(c *gin.Context, organizationID, userID int64) {
		item, err := m.Get(c.Request.Context(), organizationID)
		if err != nil {
			workbenchModelError(c, err)
			return
		}
		members, err := m.Members(c.Request.Context(), item)
		if err != nil {
			workbenchModelError(c, err)
			return
		}
		for _, member := range members {
			if member.UserID == userID {
				workbenchAPIOK(c, member)
				return
			}
		}
		workbenchAPIError(c, 404, "成员记录不存在")
	}
	organizations.POST("/:id/members", func(c *gin.Context) {
		id, ok := workbenchPathID(c, "id")
		if !ok {
			return
		}
		var input struct {
			UserID int64 `json:"user_id"`
		}
		if !workbenchBind(c, &input) {
			return
		}
		c.Set("management.audit.target_type", "workbench_member_enable")
		c.Set("management.audit.target_id", strconv.FormatInt(input.UserID, 10))
		if err := m.SetMember(c.Request.Context(), id, input.UserID, true, true); err != nil {
			workbenchModelError(c, err)
			return
		}
		memberResponse(c, id, input.UserID)
	})
	organizations.PATCH("/:id/members/:userId", func(c *gin.Context) {
		id, ok := workbenchPathID(c, "id")
		if !ok {
			return
		}
		userID, ok := workbenchPathID(c, "userId")
		if !ok {
			return
		}
		var input struct {
			Enabled *bool `json:"enabled"`
		}
		if !workbenchBind(c, &input) {
			return
		}
		if input.Enabled == nil {
			workbenchAPIError(c, 400, "请指定账号启用状态")
			return
		}
		action := "workbench_member_disable"
		if *input.Enabled {
			action = "workbench_member_enable"
		}
		c.Set("management.audit.target_type", action)
		c.Set("management.audit.target_id", strconv.FormatInt(userID, 10))
		if err := m.SetMember(c.Request.Context(), id, userID, *input.Enabled, false); err != nil {
			workbenchModelError(c, err)
			return
		}
		memberResponse(c, id, userID)
	})
	r.GET("/users/:id/workbench-authorization", ready, func(c *gin.Context) {
		userID, ok := workbenchPathID(c, "id")
		if !ok {
			return
		}
		authorization, err := model.ResolveWorkbenchAuthorization(c.Request.Context(), m.DB, userID, time.Now())
		if err != nil {
			workbenchModelError(c, err)
			return
		}
		workbenchAPIOK(c, authorization)
	})
}
