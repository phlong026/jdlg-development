package model

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	mysql "github.com/go-sql-driver/mysql"
)

func phoneIdentityTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("PHONE_IDENTITY_MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PHONE_IDENTITY_MYSQL_TEST_DSN")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.Net != "tcp" || !strings.HasPrefix(cfg.Addr, "127.0.0.1:") || !strings.HasPrefix(cfg.DBName, "p1_phone") {
		t.Fatal("unsafe phone identity fixture DSN")
	}
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, query := range []string{
		"DROP TRIGGER IF EXISTS phone_profile_update_failure",
		"DROP TABLE IF EXISTS user_identities",
		"DROP TABLE IF EXISTS user_profiles",
		"DROP TABLE IF EXISTS users",
		"CREATE TABLE users (id BIGINT UNSIGNED NOT NULL PRIMARY KEY, merge_status VARCHAR(32) NOT NULL DEFAULT 'normal', merged_to_user_id BIGINT UNSIGNED NULL) ENGINE=InnoDB",
		"CREATE TABLE user_profiles (user_id BIGINT UNSIGNED NOT NULL PRIMARY KEY, phone VARCHAR(32) NOT NULL DEFAULT '', updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP) ENGINE=InnoDB",
		"CREATE TABLE user_identities (id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY, user_id BIGINT UNSIGNED NOT NULL, identity_type VARCHAR(32) NOT NULL, identity_key VARCHAR(191) NOT NULL, verified_at TIMESTAMP NULL DEFAULT NULL, created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP, UNIQUE KEY uk_identity_type_key (identity_type, identity_key), KEY idx_identity_type_user (identity_type, user_id)) ENGINE=InnoDB",
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestBindPhoneKeepsIdentityAndProfileAtomic(t *testing.T) {
	db := phoneIdentityTestDB(t)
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
	if _, err := db.Exec("INSERT INTO users(id) VALUES (41),(42)"); err != nil {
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

func TestBindPhoneAllowsAnExplicitlyMergedAccountIdentity(t *testing.T) {
	db := phoneIdentityTestDB(t)
	if _, err := db.Exec("INSERT INTO users(id,merge_status,merged_to_user_id) VALUES (41,'normal',NULL),(42,'merged',41)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (41,''),(42,'13900000001')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (42,'phone','13900000001',NOW())"); err != nil {
		t.Fatal(err)
	}

	if err := NewUserIdentityModel(db).BindPhone(41, "13900000001"); err != nil {
		t.Fatal(err)
	}
	assertPhoneIdentityState(t, db, 41, "13900000001")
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
