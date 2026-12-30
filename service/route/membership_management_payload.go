package route

import (
	"time"

	"github.com/gin-gonic/gin"

	"service/model"
)

// buildUserWorkbenchMembershipPayload keeps the existing management API
// fields while deriving access from current time. Stored status remains useful
// history, but an active row past expired_at is no longer active permission.
func buildUserWorkbenchMembershipPayload(membership *model.UserMembership, now time.Time) gin.H {
	if membership == nil {
		return nil
	}
	status := effectiveMembershipStatus(membership, now)
	active := status == "active"
	return gin.H{
		"plan_code":                 membership.PlanCode,
		"plan_title":                membership.PlanTitle,
		"status":                    status,
		"template_download_enabled": active && membership.TemplateDownloadEnabled,
		"started_at":                membership.StartedAt,
		"granted_at":                membership.GrantedAt,
		"expired_at":                membership.ExpiredAt,
		"source_order_no":           membership.SourceOrderNo,
		"is_lifetime":               active && model.IsLifetimeMembership(membership),
	}
}

func buildOrderDetailMembershipPayload(membership *model.UserMembership, now time.Time) gin.H {
	return buildUserWorkbenchMembershipPayload(membership, now)
}
