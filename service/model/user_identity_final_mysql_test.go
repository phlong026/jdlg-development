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

func TestMergedSourcePhoneLoginMovesIdentityAndReleasesOldNumber(t *testing.T) {
	db := phoneIdentityTestDB(t)
	oldActivePhone := "13800000111"
	mergedSourcePhone := "13900000111"
	if _, err := db.Exec(`
		INSERT INTO users(id,username,password,merge_status,merged_to_user_id) VALUES
		(41,'active','','normal',NULL),(42,'middle','','merged_source',41),(43,'source','','merged_source',42)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (41,?),(42,''),(43,?)", oldActivePhone, mergedSourcePhone); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES
		(41,'phone',?,NOW()),(43,'phone',?,NOW())
	`, oldActivePhone, mergedSourcePhone); err != nil {
		t.Fatal(err)
	}

	identities := NewUserIdentityModel(db)
	lookupOwner, err := identities.GetUserIDByPhone(mergedSourcePhone)
	if err != nil || lookupOwner != 43 {
		t.Fatalf("lookupOwner=%d err=%v", lookupOwner, err)
	}
	user, err := identities.ConfirmPhoneLogin(context.Background(), lookupOwner, mergedSourcePhone, "merged-device")
	if err != nil || user == nil || user.ID != 41 {
		t.Fatalf("user=%+v err=%v", user, err)
	}
	assertPhoneIdentityState(t, db, 41, mergedSourcePhone)
	if _, err := identities.GetUserIDByPhone(oldActivePhone); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("old active phone still logs into former account: %v", err)
	}

	// Once the old number belongs to a genuinely independent person, it follows
	// normal first-registration semantics and never returns to user 41.
	newUser, isNew, err := identities.RegisterPhoneUser(context.Background(), oldActivePhone, "new-owner-device", "乡墅业主")
	if err != nil || !isNew || newUser == nil || newUser.ID == 41 {
		t.Fatalf("newUser=%+v isNew=%v err=%v", newUser, isNew, err)
	}
	oldPhoneOwner, err := identities.GetUserIDByPhone(oldActivePhone)
	if err != nil || oldPhoneOwner != newUser.ID {
		t.Fatalf("old phone owner=%d newUser=%+v err=%v", oldPhoneOwner, newUser, err)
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
}

func TestMergedSourceLoginSerializesAgainstOldPhoneLogin(t *testing.T) {
	db := phoneIdentityTestDB(t)
	oldActivePhone := "13800000131"
	mergedSourcePhone := "13900000131"
	if _, err := db.Exec(`
		INSERT INTO users(id,username,password,merge_status,merged_to_user_id) VALUES
		(41,'active','','normal',NULL),(42,'source','','merged_source',41)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO user_profiles(user_id,phone) VALUES (41,?),(42,?)", oldActivePhone, mergedSourcePhone); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO user_identities(user_id,identity_type,identity_key,verified_at) VALUES
		(41,'phone',?,NOW()),(42,'phone',?,NOW())
	`, oldActivePhone, mergedSourcePhone); err != nil {
		t.Fatal(err)
	}

	identities := NewUserIdentityModel(db)
	start := make(chan struct{})
	var wg sync.WaitGroup
	var sourceUser *User
	var sourceErr, oldErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		sourceUser, sourceErr = identities.ConfirmPhoneLogin(context.Background(), 42, mergedSourcePhone, "source-device")
	}()
	go func() {
		defer wg.Done()
		<-start
		_, oldErr = identities.ConfirmPhoneLogin(context.Background(), 41, oldActivePhone, "old-device")
	}()
	close(start)
	wg.Wait()

	if sourceErr != nil || sourceUser == nil || sourceUser.ID != 41 {
		t.Fatalf("sourceUser=%+v sourceErr=%v oldErr=%v", sourceUser, sourceErr, oldErr)
	}
	if oldErr != nil && !errors.Is(oldErr, ErrPhoneIdentityChanged) {
		t.Fatalf("unexpected old login error: %v", oldErr)
	}
	assertPhoneIdentityState(t, db, 41, mergedSourcePhone)
	if _, err := identities.GetUserIDByPhone(oldActivePhone); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("concurrent old login restored identity: %v", err)
	}
}
