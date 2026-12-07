package model

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
)

func TestUnverifiedPhonePlaceholderRequiresExplicitBinding(t *testing.T) {
	db := phoneIdentityTestDB(t)
	phone := "13800000101"
	if _, err := db.Exec("INSERT INTO users(id,username,password) VALUES (41,'u41',''),(42,'u42','')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (41,?),(42,'')", phone); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (41,'phone',?,NULL)", phone); err != nil {
		t.Fatal(err)
	}

	identities := NewUserIdentityModel(db)
	if _, err := identities.GetUserIDByPhone(phone); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unverified placeholder resolved as login identity: %v", err)
	}
	if _, _, err := identities.RegisterPhoneUser(context.Background(), phone, "device-new", "设计师"); !errors.Is(err, ErrPhoneIdentityVerificationRequired) {
		t.Fatalf("registration claimed unverified placeholder: %v", err)
	}
	if _, err := identities.ConfirmPhoneLogin(context.Background(), 41, phone, "device-new"); !errors.Is(err, ErrPhoneIdentityVerificationRequired) {
		t.Fatalf("confirmation accepted unverified placeholder: %v", err)
	}
	if err := identities.BindPhone(42, phone); !errors.Is(err, ErrPhoneIdentityConflict) {
		t.Fatalf("other account claimed placeholder: %v", err)
	}
	var users, identitiesForPhone, verified int
	if err := db.QueryRow("SELECT COUNT(*) FROM users").Scan(&users); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*),COUNT(verified_at) FROM user_identities WHERE identity_type='phone' AND identity_key=?", phone).Scan(&identitiesForPhone, &verified); err != nil {
		t.Fatal(err)
	}
	if users != 2 || identitiesForPhone != 1 || verified != 0 {
		t.Fatalf("users=%d identities=%d verified=%d", users, identitiesForPhone, verified)
	}

	// The owning account can recover explicitly: a successful authenticated
	// bind verifies the existing placeholder without creating another identity.
	if err := identities.BindPhone(41, phone); err != nil {
		t.Fatal(err)
	}
	ownerID, err := identities.GetUserIDByPhone(phone)
	if err != nil || ownerID != 41 {
		t.Fatalf("owner=%d err=%v", ownerID, err)
	}
	if _, err := identities.ConfirmPhoneLogin(context.Background(), 41, phone, "device-new"); err != nil {
		t.Fatal(err)
	}
}

func TestMergedSourcePhoneLoginCannotReplaceEffectiveAccountPhone(t *testing.T) {
	db := phoneIdentityTestDB(t)
	activePhone := "13800000111"
	mergedSourcePhone := "13900000111"
	if _, err := db.Exec(`
		INSERT INTO users(id,username,password,merge_status,merged_to_user_id) VALUES
		(41,'active','','normal',NULL),(42,'middle','','merged_source',41),(43,'source','','merged_source',42)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (41,?),(42,''),(43,?)", activePhone, mergedSourcePhone); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES
		(41,'phone',?,NOW()),(43,'phone',?,NOW())
	`, activePhone, mergedSourcePhone); err != nil {
		t.Fatal(err)
	}

	identities := NewUserIdentityModel(db)
	lookupOwner, err := identities.GetUserIDByPhone(mergedSourcePhone)
	if err != nil || lookupOwner != 43 {
		t.Fatalf("lookupOwner=%d err=%v", lookupOwner, err)
	}
	if _, err := identities.ConfirmPhoneLogin(context.Background(), lookupOwner, mergedSourcePhone, "merged-device"); !errors.Is(err, ErrPhoneIdentityConflict) {
		t.Fatalf("merged source replaced effective phone: %v", err)
	}
	if _, _, err := identities.RegisterPhoneUser(context.Background(), mergedSourcePhone, "merged-device", "设计师"); !errors.Is(err, ErrPhoneIdentityConflict) {
		t.Fatalf("registration path replaced effective phone: %v", err)
	}
	assertPhoneIdentityState(t, db, 41, activePhone)
	ownerID, err := identities.GetUserIDByPhone(mergedSourcePhone)
	if err != nil || ownerID != 43 {
		t.Fatalf("source owner=%d err=%v", ownerID, err)
	}
}

func TestMergedSourcePhoneCanFillMissingEffectiveIdentity(t *testing.T) {
	db := phoneIdentityTestDB(t)
	phone := "13900000112"
	if _, err := db.Exec(`
		INSERT INTO users(id,username,password,merge_status,merged_to_user_id) VALUES
		(41,'active','','normal',NULL),(42,'middle','','merged_source',41),(43,'source','','merged_source',42)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (41,'13800000112'),(42,''),(43,?)", phone); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (43,'phone',?,NOW())", phone); err != nil {
		t.Fatal(err)
	}

	user, err := NewUserIdentityModel(db).ConfirmPhoneLogin(context.Background(), 43, phone, "merged-device")
	if err != nil || user == nil || user.ID != 41 {
		t.Fatalf("user=%+v err=%v", user, err)
	}
	assertPhoneIdentityState(t, db, 41, phone)
}

func TestExplicitBindRetiresVerifiedPhonesAcrossMergedSources(t *testing.T) {
	db := phoneIdentityTestDB(t)
	if _, err := db.Exec(`
		INSERT INTO users(id,username,password,merge_status,merged_to_user_id) VALUES
		(41,'active','','normal',NULL),(42,'middle','','merged_source',41),(43,'source','','merged_source',42)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (41,'13800000113'),(42,'13700000113'),(43,'13900000113')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES
		(41,'phone','13800000113',NOW()),(42,'phone','13700000113',NOW()),(43,'phone','13900000113',NOW())
	`); err != nil {
		t.Fatal(err)
	}

	identities := NewUserIdentityModel(db)
	if err := identities.BindPhone(41, "13600000113"); err != nil {
		t.Fatal(err)
	}
	assertOnlyVerifiedPhone(t, db, 41, "13600000113")
	for _, retired := range []string{"13800000113", "13700000113", "13900000113"} {
		if _, err := identities.GetUserIDByPhone(retired); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("retired phone %s still authoritative: %v", retired, err)
		}
	}
	newOwner, isNew, err := identities.RegisterPhoneUser(context.Background(), "13900000113", "new-owner", "乡墅业主")
	if err != nil || !isNew || newOwner == nil || newOwner.ID == 41 {
		t.Fatalf("retired phone did not follow independent registration: user=%+v isNew=%v err=%v", newOwner, isNew, err)
	}
	var sourceProfile string
	if err := db.QueryRow("SELECT phone FROM user_profiles WHERE user_id=43").Scan(&sourceProfile); err != nil || sourceProfile != "13900000113" {
		t.Fatalf("source profile changed=%q err=%v", sourceProfile, err)
	}
}

func TestMergedPhoneLoginRejectsCycleAndExcessiveDepth(t *testing.T) {
	t.Run("cycle", func(t *testing.T) {
		db := phoneIdentityTestDB(t)
		if _, err := db.Exec("INSERT INTO users(id,username,password,merge_status,merged_to_user_id) VALUES (41,'u41','','merged_source',42),(42,'u42','','merged_source',41)"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (41,'phone','13800000121',NOW())"); err != nil {
			t.Fatal(err)
		}
		if _, err := NewUserIdentityModel(db).ConfirmPhoneLogin(context.Background(), 41, "13800000121", ""); !errors.Is(err, ErrMergedIdentityCycle) {
			t.Fatalf("err=%v", err)
		}
	})

	t.Run("depth", func(t *testing.T) {
		db := phoneIdentityTestDB(t)
		if _, err := db.Exec(`
			INSERT INTO users(id,username,password,merge_status,merged_to_user_id) VALUES
			(51,'u51','','merged_source',52),(52,'u52','','merged_source',53),(53,'u53','','merged_source',54),
			(54,'u54','','merged_source',55),(55,'u55','','merged_source',56),(56,'u56','','normal',NULL)
		`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (51,'phone','13800000122',NOW())"); err != nil {
			t.Fatal(err)
		}
		if _, err := NewUserIdentityModel(db).ConfirmPhoneLogin(context.Background(), 51, "13800000122", ""); !errors.Is(err, ErrMergedIdentityDepth) {
			t.Fatalf("err=%v", err)
		}
	})

	t.Run("missing target", func(t *testing.T) {
		db := phoneIdentityTestDB(t)
		// 合并链指向一个已经不存在的账号：属于合并状态异常，不能当成数据库故障报 500。
		if _, err := db.Exec("INSERT INTO users(id,username,password,merge_status,merged_to_user_id) VALUES (61,'u61','','merged_source',999)"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (61,'phone','13800000123',NOW())"); err != nil {
			t.Fatal(err)
		}
		if _, err := NewUserIdentityModel(db).ConfirmPhoneLogin(context.Background(), 61, "13800000123", ""); !errors.Is(err, ErrMergedIdentityInvalid) {
			t.Fatalf("err=%v, want ErrMergedIdentityInvalid", err)
		}
	})
}

func TestExplicitBindWinsAgainstConcurrentMergedSourceOTP(t *testing.T) {
	db := phoneIdentityTestDB(t)
	newPhone := "13800000131"
	mergedSourcePhone := "13900000131"
	if _, err := db.Exec(`
		INSERT INTO users(id,username,password,merge_status,merged_to_user_id) VALUES
		(41,'active','','normal',NULL),(42,'middle','','merged_source',41),(43,'source','','merged_source',42)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (41,''),(42,''),(43,?)", mergedSourcePhone); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES (43,'phone',?,NOW())", mergedSourcePhone); err != nil {
		t.Fatal(err)
	}

	identities := NewUserIdentityModel(db)
	start := make(chan struct{})
	var wg sync.WaitGroup
	var sourceErr, bindErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, sourceErr = identities.ConfirmPhoneLogin(context.Background(), 43, mergedSourcePhone, "source-device")
	}()
	go func() {
		defer wg.Done()
		<-start
		bindErr = identities.BindPhone(41, newPhone)
	}()
	close(start)
	wg.Wait()

	if bindErr != nil {
		t.Fatalf("explicit bind failed: %v (sourceErr=%v)", bindErr, sourceErr)
	}
	if sourceErr != nil && !errors.Is(sourceErr, ErrPhoneIdentityChanged) && !errors.Is(sourceErr, ErrPhoneIdentityConflict) {
		t.Fatalf("unexpected source login error: %v", sourceErr)
	}
	assertOnlyVerifiedPhone(t, db, 41, newPhone)
	if _, err := identities.GetUserIDByPhone(mergedSourcePhone); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("concurrent source OTP survived explicit bind: %v", err)
	}
}

func TestEffectiveAccountCanExplicitlyChooseMergedSourcePhone(t *testing.T) {
	db := phoneIdentityTestDB(t)
	if _, err := db.Exec(`
		INSERT INTO users(id,username,password,merge_status,merged_to_user_id) VALUES
		(41,'active','','normal',NULL),(42,'middle','','merged_source',41),(43,'source','','merged_source',42)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (41,'13800000141'),(42,'13700000141'),(43,'13900000141')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES
		(41,'phone','13800000141',NOW()),(42,'phone','13700000141',NOW()),(43,'phone','13900000141',NOW())
	`); err != nil {
		t.Fatal(err)
	}

	identities := NewUserIdentityModel(db)
	if err := identities.BindPhone(41, "13900000141"); err != nil {
		t.Fatal(err)
	}
	assertOnlyVerifiedPhone(t, db, 41, "13900000141")
}

func assertOnlyVerifiedPhone(t *testing.T, db *sql.DB, userID int64, phone string) {
	t.Helper()
	assertPhoneIdentityState(t, db, userID, phone)
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM user_identities WHERE identity_type='phone' AND verified_at IS NOT NULL").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("verified phone count=%d, want 1", count)
	}
}
