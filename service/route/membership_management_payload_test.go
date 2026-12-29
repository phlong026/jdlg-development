package route

import (
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"service/model"
)

func assertManagementMembershipContract(t *testing.T, got gin.H, wantStatus string, wantPermission, wantLifetime bool) {
	t.Helper()
	if got["status"] != wantStatus {
		t.Fatalf("status=%v want=%s", got["status"], wantStatus)
	}
	if got["template_download_enabled"] != wantPermission {
		t.Fatalf("template_download_enabled=%v want=%v", got["template_download_enabled"], wantPermission)
	}
	if got["is_lifetime"] != wantLifetime {
		t.Fatalf("is_lifetime=%v want=%v", got["is_lifetime"], wantLifetime)
	}
	wantKeys := []string{"expired_at", "granted_at", "is_lifetime", "plan_code", "plan_title", "source_order_no", "started_at", "status", "template_download_enabled"}
	gotKeys := make([]string, 0, len(got))
	for key := range got {
		gotKeys = append(gotKeys, key)
	}
	sort.Strings(gotKeys)
	if !reflect.DeepEqual(gotKeys, wantKeys) {
		t.Fatalf("public fields changed: got=%v want=%v", gotKeys, wantKeys)
	}
}

func TestUserWorkbenchMembershipUsesEffectiveExpiryAndPermission(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	membership := &model.UserMembership{
		PlanCode: "timed", PlanTitle: "限时会员", Status: "active", TemplateDownloadEnabled: true,
		StartedAt: now.Add(-48 * time.Hour), GrantedAt: now.Add(-48 * time.Hour), ExpiredAt: now.Add(-time.Second), SourceOrderNo: "before-cutover",
	}
	assertManagementMembershipContract(t, buildUserWorkbenchMembershipPayload(membership, now), "expired", false, false)
}

func TestUserWorkbenchMembershipRespectsRevocationAndClosedPermission(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	for _, status := range []string{"revoked", "inactive", "disabled"} {
		t.Run(status, func(t *testing.T) {
			membership := &model.UserMembership{
				PlanCode: model.DefaultRechargePermanentPlanCode, PlanTitle: "长期会员", Status: status, TemplateDownloadEnabled: true,
				StartedAt: now.Add(-48 * time.Hour), GrantedAt: now.Add(-48 * time.Hour), ExpiredAt: model.LifetimeMembershipExpiredAt(), SourceOrderNo: "managed-order",
			}
			assertManagementMembershipContract(t, buildUserWorkbenchMembershipPayload(membership, now), status, false, false)
		})
	}
}

func TestManagementMembershipKeepsActiveTimedAndPermanentAccess(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	timed := &model.UserMembership{Status: "active", TemplateDownloadEnabled: true, ExpiredAt: now.Add(time.Hour)}
	permanent := &model.UserMembership{PlanCode: model.DefaultRechargePermanentPlanCode, Status: "active", TemplateDownloadEnabled: true, ExpiredAt: model.LifetimeMembershipExpiredAt()}
	assertManagementMembershipContract(t, buildUserWorkbenchMembershipPayload(timed, now), "active", true, false)
	assertManagementMembershipContract(t, buildUserWorkbenchMembershipPayload(permanent, now), "active", true, true)
	timed.TemplateDownloadEnabled = false
	assertManagementMembershipContract(t, buildUserWorkbenchMembershipPayload(timed, now), "active", false, false)
	timed.ExpiredAt = now
	assertManagementMembershipContract(t, buildUserWorkbenchMembershipPayload(timed, now), "expired", false, false)
}

func TestOrderDetailMembershipRespectsRevocationAndClosedPermission(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	for _, status := range []string{"revoked", "inactive", "disabled"} {
		t.Run(status, func(t *testing.T) {
			membership := &model.UserMembership{
				PlanCode: model.DefaultRechargePermanentPlanCode, PlanTitle: "长期会员", Status: status, TemplateDownloadEnabled: true,
				StartedAt: now.Add(-48 * time.Hour), GrantedAt: now.Add(-48 * time.Hour), ExpiredAt: model.LifetimeMembershipExpiredAt(), SourceOrderNo: "managed-order",
			}
			assertManagementMembershipContract(t, buildOrderDetailMembershipPayload(membership, now), status, false, false)
		})
	}
}
