package route

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	mysql "github.com/go-sql-driver/mysql"
	"service/model"
)

func TestWorkbenchOrganizationRoutesRequirePlatformManagementSession(t *testing.T) {
	router, _, access := managementSessionRouter(t, true)
	db := sql.OpenDB(access)
	defer db.Close()
	group := router.Group("/api/v1/management", AuthRequired, ManagementAccessRequired(model.NewUserModel(db)))
	RegisterWorkbenchOrganizationRoutes(group, nil)
	for _, path := range []string{"/workbench-organizations", "/workbench-organizations/1", "/users/42/workbench-authorization"} {
		if w := managementSessionRequest(router, "GET", path, "", nil); w.Code != 401 {
			t.Fatalf("anonymous %s = %d", path, w.Code)
		}
	}
	if w := managementSessionRequest(router, "PATCH", "/workbench-organizations/1/purchased-seats", `{"purchased_seats":1,"expected_purchased_seats":0}`, nil); w.Code != 401 {
		t.Fatalf("anonymous seat change = %d", w.Code)
	}
	cookie := managementSessionLogin(t, router, "", nil)
	access.scope = "crm_only"
	for _, request := range []struct{ method, path, body string }{{"GET", "/workbench-organizations", ""}, {"POST", "/workbench-organizations/1/members", `{"user_id":42}`}, {"PATCH", "/workbench-organizations/1/members/42", `{"enabled":true}`}, {"PATCH", "/workbench-organizations/1/purchased-seats", `{"purchased_seats":1,"expected_purchased_seats":0}`}, {"GET", "/users/42/workbench-authorization", ""}} {
		if w := managementSessionRequest(router, request.method, request.path, request.body, cookie); w.Code != 403 {
			t.Fatalf("CRM-only %s = %d %s", request.path, w.Code, w.Body.String())
		}
	}
	access.scope = "platform_admin"
	if w := managementSessionRequest(router, "GET", "/workbench-organizations", "", cookie); w.Code != 503 {
		t.Fatalf("DB unavailable must not look like empty list: %d %s", w.Code, w.Body.String())
	}
}

func TestWorkbenchPurchasedSeatsRejectsLegacySessionWithoutPlatformAccess(t *testing.T) {
	router, _, access := managementSessionRouter(t, false)
	db := sql.OpenDB(access)
	defer db.Close()
	group := router.Group("/api/v1/management", AuthRequired, ManagementAccessRequired(model.NewUserModel(db)))
	RegisterWorkbenchOrganizationRoutes(group, model.NewWorkbenchOrganizationModel(db))
	cookie := managementSessionLogin(t, router, "", nil)
	access.queryError = &mysql.MySQLError{Number: 1146, Message: "management access fixture absent"}
	response := managementSessionRequest(router, "PATCH", "/workbench-organizations/1/purchased-seats", `{"purchased_seats":1,"expected_purchased_seats":0}`, cookie)
	if response.Code != 403 {
		t.Fatalf("seat change without verified platform access: %d %s", response.Code, response.Body.String())
	}
}

func TestMiniWorkbenchAuthorizationDoesNotTrustCallerUserID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	RegisterMiniWorkbenchAuthorizationRoutes(router.Group("/api/v1"), &model.UserModel{}, nil)
	for _, token := range []string{"", "forged-token"} {
		request := httptest.NewRequest("GET", "/api/v1/miniprogram/workbench-authorization?user_id=1&organization_id=1", nil)
		request.Header.Set("token", token)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != 401 {
			t.Fatalf("caller asserted identity accepted: %d %s", response.Code, response.Body.String())
		}
	}
}

func TestWorkbenchOrganizationRejectsMalformedDatesAndClientSeatLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	RegisterWorkbenchOrganizationRoutes(router.Group("/management"), model.NewWorkbenchOrganizationModel(&sql.DB{}))
	// All malformed requests must fail before touching a database. Capacity cannot
	// be supplied/expanded by the browser, and date-only ambiguous inputs are rejected.
	for _, body := range []string{
		`{}`, `{"name":"公司","starts_at":"2026-11-24","expires_at":"2027-11-24"}`,
		`{"name":"公司","starts_at":"2026-11-24T00:00:00+08:00","expires_at":"2026-11-24T00:00:00+08:00"}`,
		`{"name":"公司","starts_at":"2026-11-24T00:00:00+08:00","expires_at":"2027-11-24T00:00:00+08:00","seat_limit":100}`,
		`{"name":"公司","starts_at":"2026-11-24T00:00:00+08:00","expires_at":"2027-11-24T00:00:00+08:00","unlimited_seats":true}`,
		`{} {}`, strings.Repeat(" ", 17<<10) + `{}`,
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest("POST", "/management/workbench-organizations", strings.NewReader(body)))
		if response.Code != 400 {
			t.Fatalf("invalid create accepted: status=%d body=%s", response.Code, response.Body.String())
		}
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest("PATCH", "/management/workbench-organizations/1", strings.NewReader(`{"unlimited_seats":true}`)))
	if response.Code != 400 {
		t.Fatalf("capacity override accepted in update: %d", response.Code)
	}
	for _, body := range []string{`{"purchased_seats":1}`, `{"purchased_seats":1.5,"expected_purchased_seats":0}`, `{"purchased_seats":1,"expected_purchased_seats":0,"operator_user_id":1}`} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest("PATCH", "/management/workbench-organizations/1/purchased-seats", strings.NewReader(body)))
		if response.Code != 400 {
			t.Fatalf("invalid seat change accepted: %d %s", response.Code, response.Body.String())
		}
	}
}

func TestWorkbenchAuthorizationDiscoveryRequiresLoginWithoutProfileCompletion(t *testing.T) {
	loaded := 0
	router := profileGateTestRouter(t, func(context.Context, int64) (miniprogramProfile, error) { loaded++; return miniprogramProfile{}, nil })
	path := "/api/v1/miniprogram/workbench-authorization"
	if response := profileGateRequest(router, "GET", path, ""); response.Code != 401 {
		t.Fatalf("anonymous permission discovery=%d", response.Code)
	}
	if response := profileGateRequest(router, "GET", path, "valid"); response.Code != 200 || loaded != 0 {
		t.Fatalf("own permission metadata unexpectedly profile-gated=%d loads=%d", response.Code, loaded)
	}
	if response := profileGateRequest(router, "POST", "/api/v1/miniprogram/workbench/contents", "valid"); response.Code != 428 {
		t.Fatalf("creator profile gate bypassed=%d", response.Code)
	}
}
