package route

import (
	"database/sql"
	"strconv"
	"testing"
	"time"

	"service/internal/testmysql"
	"service/model"
)

func membershipAccessTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db := testmysql.Open(t, "MEMBERSHIP_MYSQL_TEST_DSN")
	for _, statement := range []string{
		`CREATE TABLE users (
			id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
			username VARCHAR(128) NOT NULL,
			user_type VARCHAR(32) NOT NULL DEFAULT 'miniprogram',
			status VARCHAR(32) NOT NULL DEFAULT 'active',
			banned_reason VARCHAR(255) NOT NULL DEFAULT '',
			merge_status VARCHAR(32) NOT NULL DEFAULT 'normal',
			merged_to_user_id BIGINT UNSIGNED NULL
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE user_orders (
			id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
			order_no VARCHAR(64) NOT NULL UNIQUE,
			user_id BIGINT UNSIGNED NOT NULL,
			type VARCHAR(32) NOT NULL,
			status VARCHAR(32) NOT NULL,
			amount BIGINT NOT NULL DEFAULT 0,
			order_category VARCHAR(32) NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := model.NewUserProfileModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	if err := model.NewUserMembershipModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	return db
}

func insertMembershipUser(t *testing.T, db *sql.DB, userID int64) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO users(id,username,user_type) VALUES(?,?,'miniprogram')`, userID, "user-"+strconv.FormatInt(userID, 10)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO user_profiles(user_id,nickname) VALUES(?,?)`, userID, "会员"+strconv.FormatInt(userID, 10)); err != nil {
		t.Fatal(err)
	}
}

func insertMembershipOrder(t *testing.T, db *sql.DB, userID int64, orderNo, status string, amount int64, category string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO user_orders(order_no,user_id,type,status,amount,order_category) VALUES(?,?,'recharge',?,?,?)`, orderNo, userID, status, amount, category); err != nil {
		t.Fatal(err)
	}
}

func putMembership(t *testing.T, db *sql.DB, userID int64, status string, enabled bool, expiredAt time.Time, planCode string) {
	t.Helper()
	now := time.Now().Add(-time.Hour)
	if err := model.NewUserMembershipModel(db).Upsert(&model.UserMembership{
		UserID: userID, PlanCode: planCode, PlanTitle: "测试会员", SourceOrderNo: "managed-" + planCode,
		Status: status, TemplateDownloadEnabled: enabled, StartedAt: now, GrantedAt: now, ExpiredAt: expiredAt,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMembershipOperationsRespectManagedAccessAndRechargeFallback(t *testing.T) {
	db := membershipAccessTestDB(t)
	memberships := model.NewUserMembershipModel(db)
	orders := model.NewUserOrderModel(db)
	now := time.Now()
	for id := int64(101); id <= 110; id++ {
		insertMembershipUser(t, db, id)
	}
	for _, id := range []int64{101, 102, 105, 109, 110} {
		insertMembershipOrder(t, db, id, "old-"+strconv.FormatInt(id, 10), "success", 100, "recharge")
	}
	putMembership(t, db, 101, "active", true, now.Add(-24*time.Hour), "month")
	putMembership(t, db, 102, "active", false, now.Add(24*time.Hour), "month")
	putMembership(t, db, 103, "active", true, now.Add(24*time.Hour), "month")
	putMembership(t, db, 104, "active", true, model.LifetimeMembershipExpiredAt(), model.DefaultRechargePermanentPlanCode)
	insertMembershipOrder(t, db, 106, "empty-category", "success", 100, "")
	insertMembershipOrder(t, db, 107, "zero", "success", 0, "recharge")
	insertMembershipOrder(t, db, 108, "enterprise", "success", 100, "enterprise")
	putMembership(t, db, 109, "revoked", true, model.LifetimeMembershipExpiredAt(), model.DefaultRechargePermanentPlanCode)
	putMembership(t, db, 110, "expired", false, now.Add(-24*time.Hour), "month")

	for _, tc := range []struct {
		id                        int64
		status                    string
		enabled, legacy, lifetime bool
	}{
		{101, "expired", false, false, false},
		{102, "active", false, false, false},
		{103, "active", true, false, false},
		{104, "active", true, false, true},
		{105, "legacy_active", true, true, false},
		{106, "legacy_active", true, true, false},
		{107, "inactive", false, false, false},
		{108, "inactive", false, false, false},
		{109, "revoked", false, false, false},
		{110, "expired", false, false, false},
	} {
		payload, err := buildManagementMembershipPayload(memberships, orders, tc.id)
		if err != nil {
			t.Fatal(err)
		}
		if payload["status"] != tc.status || payload["template_download_enabled"] != tc.enabled ||
			payload["legacy_recharge_member"] != tc.legacy || payload["lifetime_membership"] != tc.lifetime {
			t.Errorf("id=%d status=%v permission=%v legacy=%v lifetime=%v", tc.id, payload["status"], payload["template_download_enabled"], payload["legacy_recharge_member"], payload["lifetime_membership"])
		}
	}
	current, err := memberships.GetByUserID(101)
	if err != nil || current.Status != "active" {
		t.Errorf("membership reads must not mutate stored state: %+v, %v", current, err)
	}
	for _, tc := range []struct {
		filters membershipOperationsFilters
		want    int64
	}{
		{membershipOperationsFilters{}, 8},
		{membershipOperationsFilters{Status: "active"}, 5},
		{membershipOperationsFilters{Status: "expired"}, 3},
		{membershipOperationsFilters{Status: "legacy"}, 2},
		{membershipOperationsFilters{Status: "lifetime"}, 1},
		{membershipOperationsFilters{Status: "permission_disabled"}, 1},
		{membershipOperationsFilters{PermissionState: "disabled"}, 1},
		{membershipOperationsFilters{PermissionState: "enabled"}, 4},
	} {
		count, err := queryMembershipOperationsCount(db, tc.filters)
		if err != nil || count != tc.want {
			t.Errorf("filters=%+v count=%d want=%d err=%v", tc.filters, count, tc.want, err)
		}
		rows, total, err := queryMembershipOperationsUserRows(db, tc.filters, 20, 0)
		if err != nil || total != tc.want || len(rows) != int(tc.want) {
			t.Errorf("filters=%+v total=%d rows=%d want=%d err=%v", tc.filters, total, len(rows), tc.want, err)
		}
	}
}
