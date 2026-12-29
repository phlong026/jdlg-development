package model

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func phoneIdentityTestDB(t *testing.T) *sql.DB {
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
	schema := "p1_phone_t_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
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
		"CREATE TABLE users (id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY, username VARCHAR(64) NOT NULL, password VARCHAR(255) NULL, openid VARCHAR(128) NULL, unionid VARCHAR(128) NULL, user_type VARCHAR(32) NOT NULL DEFAULT 'miniprogram', can_withdraw TINYINT(1) NOT NULL DEFAULT 0, status VARCHAR(16) NOT NULL DEFAULT 'active', merge_status VARCHAR(32) NOT NULL DEFAULT 'normal', merged_to_user_id BIGINT UNSIGNED NULL, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, UNIQUE KEY uk_username_type(username,user_type), UNIQUE KEY uk_openid(openid)) ENGINE=InnoDB",
		"CREATE TABLE user_profiles (id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY, user_id BIGINT UNSIGNED NOT NULL UNIQUE, device_id VARCHAR(128) NOT NULL DEFAULT '', device_bind_time TIMESTAMP NULL, phone VARCHAR(32) NOT NULL DEFAULT '', identity_type VARCHAR(32) NOT NULL DEFAULT '', updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP) ENGINE=InnoDB",
		"CREATE TABLE user_identities (id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY, user_id BIGINT UNSIGNED NOT NULL, identity_type VARCHAR(32) NOT NULL, identity_key VARCHAR(191) NOT NULL, verified_at TIMESTAMP NULL DEFAULT NULL, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, UNIQUE KEY uk_identity_type_key (identity_type, identity_key), KEY idx_identity_type_user (identity_type, user_id)) ENGINE=InnoDB",
		"CREATE TABLE business_contact_consents (user_id BIGINT UNSIGNED NOT NULL PRIMARY KEY, accepted TINYINT(1) NOT NULL DEFAULT 0, revision BIGINT UNSIGNED NOT NULL DEFAULT 0, purpose VARCHAR(64) NOT NULL DEFAULT 'use_bound_phone_for_business_contact', consent_version VARCHAR(32) NOT NULL DEFAULT 'phone_contact_v1', updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP) ENGINE=InnoDB",
		"CREATE TABLE customer_leads (id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY, user_id BIGINT UNSIGNED NOT NULL, phone VARCHAR(32) NOT NULL DEFAULT '', phone_source VARCHAR(32) NOT NULL DEFAULT 'none', phone_consent_revision BIGINT UNSIGNED NOT NULL DEFAULT 0) ENGINE=InnoDB",
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestBindPhoneKeepsIdentityAndProfileAtomic(t *testing.T) {
	db := phoneIdentityTestDB(t)
	if _, err := db.Exec("INSERT INTO users(id,username,password) VALUES (41,'u41','')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (41,'13800000001')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (41,'phone','13800000001',NOW())"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TRIGGER phone_profile_update_failure BEFORE UPDATE ON user_profiles FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture profile failure'"); err != nil {
		t.Fatal(err)
	}

	identities := NewUserIdentityModel(db)
	if err := identities.BindPhone(41, "13800000002"); err == nil {
		t.Fatal("profile failure reported phone binding success")
	}
	assertPhoneIdentityState(t, db, 41, "13800000001")

	if _, err := db.Exec("DROP TRIGGER phone_profile_update_failure"); err != nil {
		t.Fatal(err)
	}
	if err := identities.BindPhone(41, "13800000002"); err != nil {
		t.Fatal(err)
	}
	assertPhoneIdentityState(t, db, 41, "13800000002")
}

func TestBindPhoneRejectsIdentityOwnedByAnotherUser(t *testing.T) {
	db := phoneIdentityTestDB(t)
	if _, err := db.Exec("INSERT INTO users(id,username) VALUES (41,'u41'),(42,'u42')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (41,'13800000001'),(42,'13900000001')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (41,'phone','13800000001',NOW()),(42,'phone','13900000001',NOW())"); err != nil {
		t.Fatal(err)
	}

	err := NewUserIdentityModel(db).BindPhone(41, "13900000001")
	if err == nil {
		t.Fatal("phone owned by another user was reassigned")
	}
	assertPhoneIdentityState(t, db, 41, "13800000001")
	assertPhoneIdentityState(t, db, 42, "13900000001")
}

// 绑定与短信登录同时命中同一个已归属号码：两条路径必须按相同顺序加锁（先账号、后身份行）。
// 顺序不一致时登录等身份行、绑定等账号行，会被数据库判成死锁，其中一方拿到回滚错误。
func TestBindPhoneAndLoginOnTheSameOwnedPhoneDoNotDeadlock(t *testing.T) {
	db := phoneIdentityTestDB(t)
	if _, err := db.Exec("INSERT INTO users(id,username,password) VALUES (41,'u41',''),(42,'u42','')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (41,'13800000001'),(42,'13900000001')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (41,'phone','13800000001',NOW()),(42,'phone','13900000001',NOW())"); err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(8)

	identities := NewUserIdentityModel(db)
	for attempt := 0; attempt < 150; attempt++ {
		start := make(chan struct{})
		errs := make([]error, 2)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			errs[0] = identities.BindPhone(42, "13800000001")
		}()
		go func() {
			defer wg.Done()
			<-start
			_, errs[1] = identities.ConfirmPhoneLogin(context.Background(), 41, "13800000001", "device-1")
		}()
		close(start)
		wg.Wait()
		if !errors.Is(errs[0], ErrPhoneIdentityConflict) {
			t.Fatalf("attempt %d: bind err=%v, want ErrPhoneIdentityConflict", attempt, errs[0])
		}
		if errs[1] != nil {
			t.Fatalf("attempt %d: login err=%v", attempt, errs[1])
		}
	}
	assertPhoneIdentityState(t, db, 41, "13800000001")
	assertPhoneIdentityState(t, db, 42, "13900000001")
}

func TestBindPhoneAllowsAnExplicitlyMergedAccountIdentity(t *testing.T) {
	db := phoneIdentityTestDB(t)
	if _, err := db.Exec("INSERT INTO users(id,username,merge_status,merged_to_user_id) VALUES (41,'u41','normal',NULL),(42,'u42','merged_source',41),(43,'u43','merged_source',42)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (41,''),(42,''),(43,'13900000001')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (43,'phone','13900000001',NOW())"); err != nil {
		t.Fatal(err)
	}

	if err := NewUserIdentityModel(db).BindPhone(41, "13900000001"); err != nil {
		t.Fatal(err)
	}
	assertPhoneIdentityState(t, db, 41, "13900000001")
}

func TestRegisterPhoneUserRefusesUnverifiedPhoneRegisteredOnEffectiveAccount(t *testing.T) {
	db := phoneIdentityTestDB(t)
	legacyPhone, profilePhone, retiredPhone := "13800000004", "13800000006", "13800000007"
	// 9：老账号，用户名就是 phone_ 加号码，资料里也是这个号码，但从未做过短信验证。
	// 10：有效账号，只有资料手机号（例如来自下载用的微信手机号授权）。
	// 11 → 12：已被合并走的旧账号，资料里留着换绑后退下来的号码。
	if _, err := db.Exec(`
		INSERT INTO users(id,username,merge_status,merged_to_user_id) VALUES
		(9,?,'normal',NULL),(10,'u10','normal',NULL),(11,'u11','merged_source',12),(12,'u12','normal',NULL)
	`, "phone_"+legacyPhone); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (9,?),(10,?),(11,?)", legacyPhone, profilePhone, retiredPhone); err != nil {
		t.Fatal(err)
	}

	identities := NewUserIdentityModel(db)
	// 挂在有效账号上却没验证过的号码：不认领，也不另起一个空账号把人分流过去。
	for _, phone := range []string{legacyPhone, profilePhone} {
		if _, isNew, err := identities.RegisterPhoneUser(context.Background(), phone, "device-1", "设计师"); !errors.Is(err, ErrPhoneIdentityUnverifiedOwner) || isNew {
			t.Fatalf("unverified phone %s registered silently: isNew=%v err=%v", phone, isNew, err)
		}
	}
	var users, legacyIdentities int
	if err := db.QueryRow("SELECT COUNT(*) FROM users").Scan(&users); err != nil || users != 4 {
		t.Fatalf("refused signup changed users: %d %v", users, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM user_identities WHERE user_id IN (9,10)").Scan(&legacyIdentities); err != nil || legacyIdentities != 0 {
		t.Fatalf("legacy accounts gained identities: %d %v", legacyIdentities, err)
	}
	// 原账号登录后显式绑定，仍然能把号码验证到自己名下。
	if err := identities.BindPhone(10, profilePhone); err != nil {
		t.Fatalf("explicit binding by the owner failed: %v", err)
	}
	assertPhoneIdentityState(t, db, 10, profilePhone)
	// 只留在已合并旧账号资料里的号码视为已经退下来，别人真实持有时照常注册。
	user, isNew, err := identities.RegisterPhoneUser(context.Background(), retiredPhone, "device-2", "乡墅业主")
	if err != nil || !isNew || user == nil || user.ID == 11 {
		t.Fatalf("retired phone did not register independently: user=%+v isNew=%v err=%v", user, isNew, err)
	}
}

func TestRegisterPhoneUserRollsBackAndRetries(t *testing.T) {
	db := phoneIdentityTestDB(t)
	phone := "13800000008"
	if _, err := db.Exec("CREATE TRIGGER phone_profile_insert_failure BEFORE INSERT ON user_profiles FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture registration failure'"); err != nil {
		t.Fatal(err)
	}

	identities := NewUserIdentityModel(db)
	if user, isNew, err := identities.RegisterPhoneUser(context.Background(), phone, "device-1", "设计师"); err == nil || isNew || user != nil {
		t.Fatalf("profile failure reported phone signup success: user=%+v isNew=%v err=%v", user, isNew, err)
	}
	var created int
	if err := db.QueryRow("SELECT COUNT(*) FROM users").Scan(&created); err != nil || created != 0 {
		t.Fatalf("failed signup left %d users: %v", created, err)
	}
	if _, err := db.Exec("DROP TRIGGER phone_profile_insert_failure"); err != nil {
		t.Fatal(err)
	}
	user, isNew, err := identities.RegisterPhoneUser(context.Background(), phone, "device-1", "设计师")
	if err != nil || !isNew || user == nil {
		t.Fatalf("user=%+v isNew=%v err=%v", user, isNew, err)
	}
	assertPhoneIdentityState(t, db, user.ID, phone)
	// 新账号的用户名要能被「按用户名」使用的接口接受（这些接口把用户名上限设为 32 个字符）。
	var username string
	if err := db.QueryRow("SELECT username FROM users WHERE id=?", user.ID).Scan(&username); err != nil || len(username) > 32 {
		t.Fatalf("username=%q len=%d err=%v, want at most 32 characters", username, len(username), err)
	}
}

func TestRegisterPhoneUserResolvesAnIdentityCreatedAfterTheInitialLookup(t *testing.T) {
	db := phoneIdentityTestDB(t)
	phone := "13800000005"
	if _, err := db.Exec("INSERT INTO users(id,username,password) VALUES (41,'u41','')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (41,?)", phone); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (41,'phone',?,NOW())", phone); err != nil {
		t.Fatal(err)
	}

	user, isNew, err := NewUserIdentityModel(db).RegisterPhoneUser(context.Background(), phone, "device-1", "设计师")
	if err != nil || isNew || user == nil || user.ID != 41 {
		t.Fatalf("user=%+v isNew=%v err=%v", user, isNew, err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count); err != nil || count != 1 {
		t.Fatalf("users=%d err=%v", count, err)
	}
}

func TestConfirmPhoneLoginRejectsAnIdentityChangedAfterLookup(t *testing.T) {
	db := phoneIdentityTestDB(t)
	if _, err := db.Exec("INSERT INTO users(id,username) VALUES (41,'u41')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (41,'13800000001')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (41,'phone','13800000001',NOW())"); err != nil {
		t.Fatal(err)
	}
	identities := NewUserIdentityModel(db)
	if err := identities.BindPhone(41, "13800000002"); err != nil {
		t.Fatal(err)
	}
	if _, err := identities.ConfirmPhoneLogin(context.Background(), 41, "13800000001", "device-1"); !errors.Is(err, ErrPhoneIdentityChanged) {
		t.Fatalf("err=%v, want ErrPhoneIdentityChanged", err)
	}
	assertPhoneIdentityState(t, db, 41, "13800000002")
}

func TestBindPhoneWithdrawsOldAccountContactWithoutHidingUserProvidedPhone(t *testing.T) {
	db := phoneIdentityTestDB(t)
	if _, err := db.Exec("INSERT INTO users(id,username) VALUES (41,'u41')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (41,'13800000001')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (41,'phone','13800000001',NOW())"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO business_contact_consents(user_id,accepted,revision) VALUES (41,1,5)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO customer_leads(user_id,phone,phone_source,phone_consent_revision) VALUES (41,'13800000001','account_bound',5),(41,'13900000009','user_provided',0),(41,'','online_only',0)"); err != nil {
		t.Fatal(err)
	}

	if err := NewUserIdentityModel(db).BindPhone(41, "13800000002"); err != nil {
		t.Fatal(err)
	}
	var accepted bool
	var revision int64
	if err := db.QueryRow("SELECT accepted,revision FROM business_contact_consents WHERE user_id=41").Scan(&accepted, &revision); err != nil {
		t.Fatal(err)
	}
	if accepted || revision != 6 {
		t.Fatalf("accepted=%v revision=%d", accepted, revision)
	}
	rows, err := db.Query("SELECT " + CustomerLeadVisiblePhoneSQL("l") + " FROM customer_leads l ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := []string{"", "13900000009", ""}
	i := 0
	for ; rows.Next(); i++ {
		var visible string
		if err := rows.Scan(&visible); err != nil {
			t.Fatal(err)
		}
		if i >= len(want) || visible != want[i] {
			t.Fatalf("visible[%d]=%q want=%v", i, visible, want)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if i != len(want) {
		t.Fatalf("visible row count=%d want=%d", i, len(want))
	}
}

func assertPhoneIdentityState(t *testing.T, db *sql.DB, userID int64, want string) {
	t.Helper()
	var profilePhone string
	if err := db.QueryRow("SELECT phone FROM user_profiles WHERE user_id=?", userID).Scan(&profilePhone); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query("SELECT identity_key FROM user_identities WHERE user_id=? AND identity_type='phone'", userID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var phones []string
	for rows.Next() {
		var phone string
		if err := rows.Scan(&phone); err != nil {
			t.Fatal(err)
		}
		phones = append(phones, phone)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if profilePhone != want || len(phones) != 1 || phones[0] != want {
		t.Fatalf("profile=%q identities=%v, want %q", profilePhone, phones, want)
	}
}
