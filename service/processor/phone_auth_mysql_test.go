package processor

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"

	"service/model"
)

// phoneIdentityStrategyFixture 在一次性库里建一个只够登录路径用的最小表结构。
// 它拒绝非回环地址，开发人员不可能把它指到生产库。
func phoneIdentityStrategyFixture(t *testing.T) (*PhoneAuthStrategy, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("PHONE_IDENTITY_MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PHONE_IDENTITY_MYSQL_TEST_DSN")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.Net != "tcp" || !strings.HasPrefix(cfg.Addr, "127.0.0.1:") || cfg.DBName != "p1_phone" {
		t.Fatal("unsafe phone identity fixture DSN")
	}
	adminConfig := cfg.Clone()
	adminConfig.DBName = ""
	admin, err := sql.Open("mysql", adminConfig.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	schema := "p1_phone_strategy_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	if _, err := admin.Exec("CREATE DATABASE `" + schema + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		_ = admin.Close()
		t.Fatal(err)
	}
	testConfig := cfg.Clone()
	testConfig.DBName = schema
	db, err := sql.Open("mysql", testConfig.FormatDSN())
	if err != nil {
		_, _ = admin.Exec("DROP DATABASE `" + schema + "`")
		_ = admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = admin.Exec("DROP DATABASE `" + schema + "`")
		_ = admin.Close()
	})
	for _, query := range []string{
		"CREATE TABLE users (id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY, username VARCHAR(64) NOT NULL, password VARCHAR(255) NULL, user_type VARCHAR(32) NOT NULL DEFAULT 'miniprogram', merge_status VARCHAR(32) NOT NULL DEFAULT 'normal', merged_to_user_id BIGINT UNSIGNED NULL) ENGINE=InnoDB",
		"CREATE TABLE user_profiles (user_id BIGINT UNSIGNED NOT NULL UNIQUE, device_id VARCHAR(128) NOT NULL DEFAULT '', device_bind_time TIMESTAMP NULL, phone VARCHAR(32) NOT NULL DEFAULT '', identity_type VARCHAR(32) NOT NULL DEFAULT '') ENGINE=InnoDB",
		"CREATE TABLE user_identities (id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY, user_id BIGINT UNSIGNED NOT NULL, identity_type VARCHAR(32) NOT NULL, identity_key VARCHAR(191) NOT NULL, verified_at TIMESTAMP NULL DEFAULT NULL, UNIQUE KEY uk_identity_type_key (identity_type, identity_key)) ENGINE=InnoDB",
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	return NewPhoneAuthStrategy(nil, nil, nil, model.NewUserIdentityModel(db)), db
}

// 路由层靠 errors.Is 识别归属类错误并给出 409 提示。登录策略夹在模型与路由之间，
// 一旦它把错误换成普通文案，用户看到的就会是 500「登录服务暂不可用」。
func TestPhoneLoginPassesOwnershipErrorsThroughToTheRoute(t *testing.T) {
	strategy, db := phoneIdentityStrategyFixture(t)
	if _, err := db.Exec(`
		INSERT INTO users(id,username,password,merge_status,merged_to_user_id) VALUES
		(10,'u10','','normal',NULL),(41,'u41','','normal',NULL),(61,'u61','','merged_source',999)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (10,'13800000006')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (41,'phone','13800000002',NULL),(61,'phone','13800000123',NOW())"); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		phone string
		want  error
	}{
		// 号码挂在有效账号的资料里却没有身份行：拒绝注册（接口 40906）。
		{"unverified owner", "13800000006", model.ErrPhoneIdentityUnverifiedOwner},
		// 身份行还没验证过：要求原账号显式绑定（接口 40902）。
		{"unverified placeholder", "13800000002", model.ErrPhoneIdentityVerificationRequired},
		// 合并链指向的账号不存在：合并状态异常（接口 40904）。
		{"missing merge target", "13800000123", model.ErrMergedIdentityInvalid},
	}
	for _, tc := range cases {
		result, err := strategy.Login(context.Background(), &PhoneLoginRequest{Phone: tc.phone, Code: "123456"})
		if result != nil || !errors.Is(err, tc.want) {
			t.Fatalf("%s: result=%+v err=%v, want %v", tc.name, result, err, tc.want)
		}
	}
	var users int
	if err := db.QueryRow("SELECT COUNT(*) FROM users").Scan(&users); err != nil || users != 3 {
		t.Fatalf("refused logins changed users: %d %v", users, err)
	}
}
