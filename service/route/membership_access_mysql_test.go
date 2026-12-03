package route

import (
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"service/model"
)

func membershipAccessTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("MEMBERSHIP_MYSQL_TEST_DSN"))
	if dsn == "" {
		t.Skip("requires disposable MEMBERSHIP_MYSQL_TEST_DSN")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, statement := range []string{
		`DROP TABLE IF EXISTS legacy_download_entitlements`,
		`DROP TABLE IF EXISTS legacy_download_entitlement_snapshots`,
		`DROP TABLE IF EXISTS user_profiles`,
		`DROP TABLE IF EXISTS user_memberships`,
		`DROP TABLE IF EXISTS user_orders`,
		`DROP TABLE IF EXISTS users`,
		`CREATE TABLE users (
			id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
			username VARCHAR(128) NOT NULL,
			user_type VARCHAR(32) NOT NULL DEFAULT 'miniprogram'
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`,
		`CREATE TABLE user_profiles (
			user_id BIGINT UNSIGNED NOT NULL PRIMARY KEY,
			nickname VARCHAR(128) NOT NULL DEFAULT ''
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

func applyMembershipSQLFile(t *testing.T, db *sql.DB, name string) {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "sql", name))
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range strings.Split(string(content), ";") {
		statement = strings.TrimSpace(statement)
		if statement == "" || strings.HasPrefix(statement, "--") && !strings.Contains(statement, "\n") {
			continue
		}
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, statement)
		}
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

func TestResolveUserMembershipAccessUsesManagedStateAndFrozenLegacyOrders(t *testing.T) {
	db := membershipAccessTestDB(t)
	orders := model.NewUserOrderModel(db)
	memberships := model.NewUserMembershipModel(db)
	now := time.Now()
	for userID := int64(101); userID <= 109; userID++ {
		insertMembershipUser(t, db, userID)
	}

	insertMembershipOrder(t, db, 101, "old-expired", "success", 100, "recharge")
	putMembership(t, db, 101, "active", true, now.Add(-24*time.Hour), "month")
	insertMembershipOrder(t, db, 102, "old-disabled", "success", 100, "recharge")
	putMembership(t, db, 102, "active", false, now.Add(24*time.Hour), "month")
	putMembership(t, db, 103, "active", true, now.Add(24*time.Hour), "month")
	putMembership(t, db, 104, "active", true, model.LifetimeMembershipExpiredAt(), model.DefaultRechargePermanentPlanCode)
	insertMembershipOrder(t, db, 105, "old-legacy-a", "success", 100, "recharge")
	insertMembershipOrder(t, db, 105, "old-legacy-b", "success", 200, "")
	insertMembershipOrder(t, db, 106, "old-refunded", "success", 100, "recharge")
	insertMembershipOrder(t, db, 107, "old-zero", "success", 0, "recharge")
	insertMembershipOrder(t, db, 108, "old-enterprise", "success", 100, "enterprise")

	applyMembershipSQLFile(t, db, "legacy_download_entitlements_schema_up.sql")
	applyMembershipSQLFile(t, db, "legacy_download_entitlements_snapshot.sql")
	if _, err := db.Exec(`UPDATE user_orders SET status='refunded' WHERE order_no='old-refunded'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE user_orders SET status='refunded' WHERE order_no='old-legacy-a'`); err != nil {
		t.Fatal(err)
	}
	insertMembershipOrder(t, db, 109, "new-after-snapshot", "success", 100, "recharge")
	// Reapplying the snapshot must not admit orders created after the first completed freeze.
	applyMembershipSQLFile(t, db, "legacy_download_entitlements_snapshot.sql")

	tests := []struct {
		name       string
		userID     int64
		entitled   bool
		legacy     bool
		wantStatus string
	}{
		{"expired managed membership cannot fall back", 101, false, false, "expired"},
		{"explicitly disabled active membership", 102, false, false, "active"},
		{"active timed membership", 103, true, false, "active"},
		{"permanent membership", 104, true, false, "active"},
		{"frozen old recharge", 105, true, true, "legacy_active"},
		{"refunded frozen recharge", 106, false, false, "inactive"},
		{"zero recharge excluded", 107, false, false, "inactive"},
		{"enterprise order excluded", 108, false, false, "inactive"},
		{"new order after snapshot excluded", 109, false, false, "inactive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			access, err := resolveUserMembershipAccess(memberships, orders, tt.userID)
			if err != nil {
				t.Fatal(err)
			}
			if access.HasEntitlement != tt.entitled || access.LegacyRecharge != tt.legacy {
				t.Fatalf("access=%+v, want entitlement=%v legacy=%v", access, tt.entitled, tt.legacy)
			}
			payload := buildUserMembershipPayload(access.CurrentMembership, access.LegacyRecharge, access.HasEntitlement)
			if got := payload["status"]; got != tt.wantStatus {
				t.Fatalf("status=%v, want %s", got, tt.wantStatus)
			}
			if got, _ := payload["template_download_enabled"].(bool); got != tt.entitled {
				t.Fatalf("payload permission=%v, want %v", got, tt.entitled)
			}
		})
	}

	var frozen int
	if err := db.QueryRow(`SELECT COUNT(*) FROM legacy_download_entitlements WHERE user_id=105`).Scan(&frozen); err != nil {
		t.Fatal(err)
	}
	if frozen != 2 {
		t.Fatalf("each qualifying original order must remain independently frozen, got %d", frozen)
	}
	var storedStatus string
	if err := db.QueryRow(`SELECT status FROM user_memberships WHERE user_id=101`).Scan(&storedStatus); err != nil {
		t.Fatal(err)
	}
	if storedStatus != "active" {
		t.Fatalf("read-side expiry must not write membership state, stored status=%s", storedStatus)
	}

	assertMembershipCount := func(filters membershipOperationsFilters, want int64) {
		t.Helper()
		got, err := queryMembershipOperationsCount(db, filters)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("filters=%+v count=%d want=%d", filters, got, want)
		}
	}
	assertMembershipCount(membershipOperationsFilters{}, 5) // four managed rows + one valid legacy user
	assertMembershipCount(membershipOperationsFilters{Status: "active"}, 4)
	assertMembershipCount(membershipOperationsFilters{Status: "expired"}, 1)
	assertMembershipCount(membershipOperationsFilters{Status: "legacy"}, 1)
	assertMembershipCount(membershipOperationsFilters{PermissionState: "disabled"}, 1)
}

func TestLegacyFallbackBeforeSnapshotDoesNotDenyExistingCustomer(t *testing.T) {
	db := membershipAccessTestDB(t)
	insertMembershipOrder(t, db, 201, "predeploy-old", "success", 100, "recharge")
	access, err := resolveUserMembershipAccess(model.NewUserMembershipModel(db), model.NewUserOrderModel(db), 201)
	if err != nil {
		t.Fatal(err)
	}
	if !access.HasEntitlement || !access.LegacyRecharge {
		t.Fatalf("pre-snapshot fallback denied existing customer: %+v", access)
	}
}
