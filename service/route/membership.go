package route

import (
	"database/sql"
	"net/http"
	"service/model"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
)

func formatMembershipTimeText(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.Format("2006-01-02 15:04")
}

func buildMembershipBenefitText(plan *model.MembershipPlan) string {
	if plan == nil || plan.DurationDays <= 0 {
		return ""
	}
	title := plan.Title
	if title == "" {
		title = "模板下载会员"
	}
	return "赠" + strconv.Itoa(plan.DurationDays) + "天" + title
}

func buildMembershipPlanPayload(plan *model.MembershipPlan) gin.H {
	benefitText := buildMembershipBenefitText(plan)
	return gin.H{
		"id":                        plan.ID,
		"plan_code":                 plan.PlanCode,
		"title":                     plan.Title,
		"description":               plan.Description,
		"badge_text":                plan.BadgeText,
		"recharge_amount_fen":       plan.RechargeAmountFen,
		"duration_days":             plan.DurationDays,
		"template_download_enabled": plan.TemplateDownloadEnabled,
		"is_enabled":                plan.IsEnabled,
		"sort_order":                plan.SortOrder,
		"download_validity_days":    plan.DownloadValidityDays,
		"max_total_downloads":       plan.MaxTotalDownloads,
		"daily_download_limit":      plan.DailyDownloadLimit,
		"rate_limit_per_minute":     plan.RateLimitPerMinute,
		"benefit_text":              benefitText,
		"created_at":                plan.CreatedAt,
		"updated_at":                plan.UpdatedAt,
	}
}

type userMembershipAccess struct {
	CurrentMembership *model.UserMembership
	ActiveMembership  *model.UserMembership
	LegacyRecharge    bool
	HasEntitlement    bool
}

func resolveUserMembershipAccess(userMembershipModel *model.UserMembershipModel, userOrderModel *model.UserOrderModel, userID int64) (userMembershipAccess, error) {
	var access userMembershipAccess
	if userID <= 0 {
		return access, nil
	}
	if userMembershipModel != nil {
		current, err := userMembershipModel.GetByUserID(userID)
		if err != nil && err != sql.ErrNoRows {
			return access, err
		}
		if err == nil && current != nil {
			access.CurrentMembership = current
			if current.Status == "active" && current.ExpiredAt.After(time.Now()) {
				access.ActiveMembership = current
				access.HasEntitlement = current.TemplateDownloadEnabled
			}
			// Any managed row is authoritative, including expired, revoked and
			// explicitly disabled rows. It must never regain access through an
			// older recharge order.
			return access, nil
		}
	}
	if userOrderModel != nil {
		legacyRecharge, _, err := userOrderModel.LegacyDownloadEntitlement(userID)
		if err != nil {
			return access, err
		}
		access.LegacyRecharge = legacyRecharge
		access.HasEntitlement = legacyRecharge
	}
	return access, nil
}

func buildUserMembershipPayload(currentMembership *model.UserMembership, legacyRecharge bool, hasEntitlement bool) gin.H {
	payload := gin.H{
		"has_membership":            currentMembership != nil,
		"legacy_recharge_member":    legacyRecharge,
		"download_member_label":     "下载会员",
		"template_download_enabled": hasEntitlement,
		"lifetime_membership":       false,
		"status":                    "inactive",
		"plan_code":                 "",
		"plan_title":                "",
		"source_order_no":           "",
		"started_at":                nil,
		"granted_at":                nil,
		"expired_at":                nil,
		"started_at_text":           "",
		"granted_at_text":           "",
		"expired_at_text":           "",
		"remaining_days":            0,
	}
	if currentMembership == nil {
		if legacyRecharge {
			payload["status"] = "legacy_active"
		}
		return payload
	}
	effectiveStatus := currentMembership.Status
	if effectiveStatus == "active" && !currentMembership.ExpiredAt.After(time.Now()) {
		effectiveStatus = "expired"
	}
	isLifetime := effectiveStatus == "active" && model.IsLifetimeMembership(currentMembership)
	remaining := int(time.Until(currentMembership.ExpiredAt).Hours() / 24)
	if !isLifetime && time.Until(currentMembership.ExpiredAt) > 0 {
		remaining += 1
		if remaining < 1 {
			remaining = 1
		}
	}
	if remaining < 0 {
		remaining = 0
	}
	payload["has_membership"] = true
	payload["legacy_recharge_member"] = legacyRecharge
	payload["download_member_label"] = currentMembership.PlanTitle
	payload["template_download_enabled"] = hasEntitlement
	payload["lifetime_membership"] = isLifetime
	payload["status"] = effectiveStatus
	payload["plan_code"] = currentMembership.PlanCode
	payload["plan_title"] = currentMembership.PlanTitle
	payload["source_order_no"] = currentMembership.SourceOrderNo
	payload["started_at"] = currentMembership.StartedAt
	payload["granted_at"] = currentMembership.GrantedAt
	payload["expired_at"] = currentMembership.ExpiredAt
	payload["started_at_text"] = formatMembershipTimeText(currentMembership.StartedAt)
	payload["granted_at_text"] = formatMembershipTimeText(currentMembership.GrantedAt)
	if isLifetime {
		payload["expired_at_text"] = "长期有效"
		payload["remaining_days"] = 0
		return payload
	}
	payload["expired_at_text"] = formatMembershipTimeText(currentMembership.ExpiredAt)
	payload["remaining_days"] = remaining
	return payload
}

func RegisterMembershipRoutes(r *gin.RouterGroup, codeSessionModel *model.CodeSessionRedisModel, membershipPlanModel *model.MembershipPlanModel, userMembershipModel *model.UserMembershipModel, userOrderModel *model.UserOrderModel) {
	r.GET("/membership/plans", func(c *gin.Context) {
		if membershipPlanModel == nil {
			c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{"list": []gin.H{}}})
			return
		}
		plans, err := membershipPlanModel.ListEnabled()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "获取会员计划失败: " + err.Error()})
			return
		}
		list := make([]gin.H, 0, len(plans))
		for _, plan := range plans {
			list = append(list, buildMembershipPlanPayload(plan))
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": gin.H{"list": list}})
	})

	user := r.Group("/user")
	user.Use(TokenAuthRequired(codeSessionModel))
	user.GET("/membership", func(c *gin.Context) {
		codeSession := GetTokenCodeSession(c)
		if codeSession == nil {
			c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "msg": "未通过token验证"})
			return
		}
		access, err := resolveUserMembershipAccess(userMembershipModel, userOrderModel, codeSession.UserID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "msg": "获取会员状态失败: " + err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "success", "data": buildUserMembershipPayload(access.CurrentMembership, access.LegacyRecharge, access.HasEntitlement)})
	})
}
