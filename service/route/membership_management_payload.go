package route

import (
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"service/model"
)

// buildManagedMembershipManagementPayload keeps the existing management API
// fields while deriving access from current time. Stored status remains useful
// history, but an active row past expired_at is no longer active permission.
func buildManagedMembershipManagementPayload(membership *model.UserMembership, now time.Time) gin.H {
	if membership == nil {
		return nil
	}
	status := strings.TrimSpace(membership.Status)
	active := status == "active" && membership.ExpiredAt.After(now)
	if status == "active" && !active {
		status = "expired"
	}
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

func buildUserWorkbenchMembershipPayload(membership *model.UserMembership, now time.Time) gin.H {
	return buildManagedMembershipManagementPayload(membership, now)
}

func buildOrderDetailMembershipPayload(membership *model.UserMembership, now time.Time) gin.H {
	return buildManagedMembershipManagementPayload(membership, now)
}
