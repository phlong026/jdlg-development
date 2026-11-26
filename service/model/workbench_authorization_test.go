package model

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func TestWorkbenchAuthorizationValidityAndRevocation(t *testing.T) {
	start := time.Date(2026, 11, 24, 0, 0, 0, 0, time.FixedZone("CST", 8*60*60))
	end := start.Add(24 * time.Hour)
	enabled, disabled := true, false
	base := WorkbenchAuthorization{OrganizationID: 1, OrganizationName: "测试机构", SeatLimit: 10, StartsAt: &start, ExpiresAt: &end, MemberEnabled: &enabled}
	cases := []struct {
		name                string
		now                 time.Time
		kind, status, merge string
		orgEnabled          bool
		member              *bool
		expected            string
	}{
		{"before start", start.Add(-time.Millisecond), "miniprogram", "active", "normal", true, &enabled, "not_started"},
		{"inclusive start", start, "miniprogram", "active", "normal", true, &enabled, "active"},
		{"last millisecond", end.Add(-time.Millisecond), "miniprogram", "active", "normal", true, &enabled, "active"},
		{"exclusive expiry", end, "miniprogram", "active", "normal", true, &enabled, "expired"},
		{"paused company", start, "miniprogram", "active", "normal", false, &enabled, "organization_disabled"},
		{"revoked member", start, "miniprogram", "active", "normal", true, &disabled, "member_disabled"},
		{"banned account", start, "miniprogram", "banned", "normal", true, &enabled, "account_banned"},
		{"management identity", start, "management", "active", "normal", true, &enabled, "unauthorized"},
		{"merged source", start, "miniprogram", "active", "merged_source", true, &enabled, "unauthorized"},
		{"no membership", start, "miniprogram", "active", "normal", true, nil, "unauthorized"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			a := base
			a.MemberEnabled = tt.member
			a.Allowed = true // re-evaluation must clear an earlier allowance
			got := evaluateWorkbenchAuthorization(a, tt.kind, tt.status, tt.merge, tt.orgEnabled, tt.now)
			if got.Status != tt.expected || got.Allowed != (tt.expected == "active") {
				t.Fatalf("got %+v, want %s", got, tt.expected)
			}
		})
	}
}
func TestWorkbenchOrganizationValidation(t *testing.T) {
	now := time.Now()
	valid := WorkbenchOrganization{Name: "  公司  ", StartsAt: now, ExpiresAt: now.Add(time.Hour)}
	if err := ValidateWorkbenchOrganization(&valid); err != nil || valid.Name != "公司" {
		t.Fatal(valid, err)
	}
	for _, v := range []WorkbenchOrganization{{Name: "", StartsAt: now, ExpiresAt: now.Add(time.Hour)}, {Name: "公司", StartsAt: now, ExpiresAt: now}, {Name: "公司", StartsAt: now, ExpiresAt: now.Add(-time.Hour)}, {Name: strings.Repeat("字", 121), StartsAt: now, ExpiresAt: now.Add(time.Hour)}} {
		if err := ValidateWorkbenchOrganization(&v); err == nil {
			t.Fatalf("accepted invalid organization: %+v", v)
		}
	}
}

// Only explicitly configured, disposable loopback schemas are accepted. This test
// never reads MYSQL_DSN and creates/drops a uniquely named schema of its own.
func workbenchAuthorizationTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("WORKBENCH_AUTH_MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable WORKBENCH_AUTH_MYSQL_TEST_DSN")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.Net != "tcp" || !strings.HasPrefix(cfg.Addr, "127.0.0.1:") || !strings.HasPrefix(cfg.DBName, "jdlg_workbench_test") {
		t.Fatal("unsafe workbench fixture DSN")
	}
	adminCfg := cfg.Clone()
	adminCfg.DBName = ""
	admin, err := sql.Open("mysql", adminCfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	schema := "jdlg_workbench_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	if _, err = admin.Exec("CREATE DATABASE `" + schema + "` CHARACTER SET utf8mb4"); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	cfg.DBName = schema
	cfg.ParseTime = true
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close(); admin.Exec("DROP DATABASE `" + schema + "`"); admin.Close() })
	for _, ddl := range []string{
		`CREATE TABLE users(id BIGINT UNSIGNED PRIMARY KEY,username VARCHAR(64) NOT NULL DEFAULT '',user_type VARCHAR(24) NOT NULL DEFAULT 'miniprogram',status VARCHAR(24) DEFAULT 'active',merge_status VARCHAR(24) DEFAULT 'normal') ENGINE=InnoDB`,
		`CREATE TABLE user_profiles(user_id BIGINT UNSIGNED PRIMARY KEY,nickname VARCHAR(128) NOT NULL DEFAULT '',phone VARCHAR(64) NOT NULL DEFAULT '',enterprise_wechat_contact VARCHAR(64) NOT NULL DEFAULT '') ENGINE=InnoDB`,
		`CREATE TABLE user_memberships(user_id BIGINT UNSIGNED PRIMARY KEY,status VARCHAR(24),expired_at DATETIME) ENGINE=InnoDB`,
	} {
		if _, err = db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	if err = NewWorkbenchOrganizationModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	for id := 1; id <= 40; id++ {
		if _, err = db.Exec(`INSERT INTO users(id) VALUES(?)`, id); err != nil {
			t.Fatal(err)
		}
	}
	return db
}
func createWorkbenchTestOrganization(t *testing.T, m *WorkbenchOrganizationModel, name string) WorkbenchOrganization {
	t.Helper()
	now := time.Now()
	o := WorkbenchOrganization{Name: name, Enabled: true, StartsAt: now.Add(-time.Hour), ExpiresAt: now.Add(24 * time.Hour)}
	if err := m.Create(context.Background(), &o); err != nil {
		t.Fatal(err)
	}
	return o
}

func TestWorkbenchAuthorizationMySQLSeatConcurrencyAndReuse(t *testing.T) {
	db := workbenchAuthorizationTestDB(t)
	db.SetMaxOpenConns(25)
	m := NewWorkbenchOrganizationModel(db)
	ctx := context.Background()
	o := createWorkbenchTestOrganization(t, m, "并发名额")
	var wg sync.WaitGroup
	results := make(chan error, 20)
	start := make(chan struct{})
	for user := int64(1); user <= 20; user++ {
		wg.Add(1)
		go func(id int64) { defer wg.Done(); <-start; results <- m.SetMember(ctx, o.ID, id, true, true) }(user)
	}
	close(start)
	wg.Wait()
	close(results)
	success, full := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, ErrWorkbenchSeatLimit) {
			full++
		} else {
			t.Fatal(err)
		}
	}
	if success != 10 || full != 10 {
		t.Fatalf("capacity race success=%d full=%d", success, full)
	}
	got, err := m.Get(ctx, o.ID)
	if err != nil || got.UsedSeats != 10 || got.RemainingSeats != 0 {
		t.Fatal(got, err)
	}
	members, err := m.Members(ctx, got)
	if err != nil {
		t.Fatal(err)
	}
	first := members[0].UserID
	if err = m.SetMember(ctx, o.ID, first, true, true); err != nil {
		t.Fatalf("retry consumed extra seat: %v", err)
	}
	if err = m.SetMember(ctx, o.ID, first, false, false); err != nil {
		t.Fatal(err)
	}
	if err = m.SetMember(ctx, o.ID, 21, true, true); err != nil {
		t.Fatal(err)
	}
	if err = m.SetMember(ctx, o.ID, first, true, false); !errors.Is(err, ErrWorkbenchSeatLimit) {
		t.Fatalf("re-enable bypassed quota: %v", err)
	}
	got, err = m.Get(ctx, o.ID)
	if err != nil || got.UsedSeats != 10 {
		t.Fatal(got, err)
	}
	members, err = m.Members(ctx, got)
	if err != nil || len(members) != 11 {
		t.Fatalf("disabled history lost: %d %v", len(members), err)
	}
	a, err := ResolveWorkbenchAuthorization(ctx, db, first, time.Now())
	if err != nil || a.Allowed || a.Status != "member_disabled" {
		t.Fatal(a, err)
	}
}

func TestWorkbenchAuthorizationMySQLCrossOrganizationAndFreshStatus(t *testing.T) {
	db := workbenchAuthorizationTestDB(t)
	m := NewWorkbenchOrganizationModel(db)
	ctx := context.Background()
	a := createWorkbenchTestOrganization(t, m, "机构甲")
	b := createWorkbenchTestOrganization(t, m, "机构乙")
	results := make(chan error, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, id := range []int64{a.ID, b.ID} {
		wg.Add(1)
		go func(id int64) { defer wg.Done(); <-start; results <- m.SetMember(ctx, id, 1, true, true) }(id)
	}
	close(start)
	wg.Wait()
	close(results)
	ok, conflict := 0, 0
	for err := range results {
		if err == nil {
			ok++
		} else if errors.Is(err, ErrWorkbenchOtherOrganization) {
			conflict++
		} else {
			t.Fatal(err)
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("cross-company race=%d/%d", ok, conflict)
	}
	entitlement, err := ResolveWorkbenchAuthorization(ctx, db, 1, time.Now())
	if err != nil || !entitlement.Allowed {
		t.Fatal(entitlement, err)
	}
	current, err := m.Get(ctx, entitlement.OrganizationID)
	if err != nil {
		t.Fatal(err)
	}
	current.Enabled = false
	if err = m.Update(ctx, &current); err != nil {
		t.Fatal(err)
	}
	entitlement, err = ResolveWorkbenchAuthorization(ctx, db, 1, time.Now())
	if err != nil || entitlement.Status != "organization_disabled" || entitlement.Allowed {
		t.Fatal(entitlement, err)
	}
	current.Enabled = true
	current.ExpiresAt = time.Now().Add(-time.Minute)
	current.StartsAt = current.ExpiresAt.Add(-time.Hour)
	if err = m.Update(ctx, &current); err != nil {
		t.Fatal(err)
	}
	entitlement, err = ResolveWorkbenchAuthorization(ctx, db, 1, time.Now())
	if err != nil || entitlement.Status != "expired" {
		t.Fatal(entitlement, err)
	}
	if _, err = db.Exec(`UPDATE users SET status='banned' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	entitlement, err = ResolveWorkbenchAuthorization(ctx, db, 1, time.Now())
	if err != nil || entitlement.Status != "account_banned" {
		t.Fatal(entitlement, err)
	}
	if err = m.SetMember(ctx, current.ID, 1, false, false); err != nil {
		t.Fatal("must be able to release a banned account seat", err)
	}
	if err = m.SetMember(ctx, current.ID, 1, true, false); !errors.Is(err, ErrWorkbenchUserUnavailable) {
		t.Fatal("banned account enabled", err)
	}
}

func TestWorkbenchAuthorizationMySQLUnlimitedCapacityIsPerOrganization(t *testing.T) {
	db := workbenchAuthorizationTestDB(t)
	m := NewWorkbenchOrganizationModel(db)
	ctx := context.Background()
	legacy := createWorkbenchTestOrganization(t, m, "存量工作台授权")
	regular := createWorkbenchTestOrganization(t, m, legacy.Name)
	if _, err := db.Exec(`ALTER TABLE workbench_organizations DROP COLUMN unlimited_seats`); err != nil {
		t.Fatal(err)
	}
	if err := m.InitTable(); err != nil {
		t.Fatalf("upgrade existing organization table: %v", err)
	}
	if _, err := db.Exec(`UPDATE workbench_organizations SET unlimited_seats=TRUE WHERE id=?`, legacy.ID); err != nil {
		t.Fatal(err)
	}
	for id := int64(1); id <= 12; id++ {
		if err := m.SetMember(ctx, legacy.ID, id, true, true); err != nil {
			t.Fatalf("add legacy member %d: %v", id, err)
		}
	}
	for id := int64(21); id <= 30; id++ {
		if err := m.SetMember(ctx, regular.ID, id, true, true); err != nil {
			t.Fatalf("add regular member %d: %v", id, err)
		}
	}
	if err := m.SetMember(ctx, regular.ID, 31, true, true); !errors.Is(err, ErrWorkbenchSeatLimit) {
		t.Fatalf("ordinary institution with the same name bypassed capacity: %v", err)
	}
	if err := m.SetMember(ctx, legacy.ID, 21, true, true); !errors.Is(err, ErrWorkbenchOtherOrganization) {
		t.Fatalf("unlimited institution bypassed the one-institution rule: %v", err)
	}
	got, err := m.Get(ctx, legacy.ID)
	if err != nil || !got.UnlimitedSeats || got.UsedSeats != 12 || got.SeatLimit != 0 || got.RemainingSeats != 0 {
		t.Fatalf("unlimited institution capacity: %+v %v", got, err)
	}
	statuses, err := WorkbenchAuthorizationsForUsers(ctx, db, []int64{12, 21, 31})
	if err != nil || !statuses[12].Allowed || !statuses[12].UnlimitedSeats || statuses[12].SeatLimit != 0 ||
		!statuses[21].Allowed || statuses[21].UnlimitedSeats || statuses[21].SeatLimit != WorkbenchSeatLimit || statuses[31].Allowed {
		t.Fatalf("workbench status capacity: %+v %v", statuses, err)
	}
	if err := m.SetMember(ctx, legacy.ID, 12, false, false); err != nil {
		t.Fatal(err)
	}
	if err := m.SetMember(ctx, legacy.ID, 12, true, false); err != nil {
		t.Fatalf("re-enable unlimited institution member over ten: %v", err)
	}
}

func TestWorkbenchAuthorizationMySQLUserFilterParityAndNoImplicitGrant(t *testing.T) {
	db := workbenchAuthorizationTestDB(t)
	m := NewWorkbenchOrganizationModel(db)
	ctx := context.Background()
	o := createWorkbenchTestOrganization(t, m, "筛选")
	if _, err := db.Exec(`CREATE TABLE certification_applications(user_id BIGINT, type VARCHAR(24),status VARCHAR(24),identity_type VARCHAR(24))`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO certification_applications VALUES(1,'designer','approved','设计师')`); err != nil {
		t.Fatal(err)
	}
	unlicensed, err := ResolveWorkbenchAuthorization(ctx, db, 1, time.Now())
	if err != nil || unlicensed.Allowed || unlicensed.Status != "unauthorized" {
		t.Fatalf("certification granted entry: %+v %v", unlicensed, err)
	}
	if err = m.SetMember(ctx, o.ID, 2, true, true); err != nil {
		t.Fatal(err)
	} // ordinary, uncertified WeChat account
	if err = m.SetMember(ctx, o.ID, 3, true, true); err != nil {
		t.Fatal(err)
	}
	if err = m.SetMember(ctx, o.ID, 3, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`UPDATE users SET status='banned' WHERE id=4`); err != nil {
		t.Fatal(err)
	}
	all, err := WorkbenchAuthorizationsForUsers(ctx, db, []int64{1, 2, 3, 4})
	if err != nil {
		t.Fatal(err)
	}
	if !all[2].Allowed || all[3].Status != "member_disabled" || all[4].Status != "account_banned" {
		t.Fatal(all)
	}
	users := NewUserModel(db)
	for _, tt := range []struct {
		status string
		count  int64
	}{{"active", 1}, {"member_disabled", 1}, {"account_banned", 1}, {"unauthorized", 37}} {
		count, err := users.CountManagementUsers(ManagementUserListFilters{WorkbenchStatus: tt.status})
		if err != nil || count != tt.count {
			t.Fatalf("filter %s got %d %v", tt.status, count, err)
		}
	}
	if count, err := users.CountManagementUsers(ManagementUserListFilters{WorkbenchOrganizationID: o.ID}); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	// A newer disabled historical institution cannot hide the current enabled grant.
	second := createWorkbenchTestOrganization(t, m, "历史")
	if err = m.SetMember(ctx, o.ID, 2, false, false); err != nil {
		t.Fatal(err)
	}
	if err = m.SetMember(ctx, second.ID, 2, true, true); err != nil {
		t.Fatal(err)
	}
	if err = m.SetMember(ctx, second.ID, 2, false, false); err != nil {
		t.Fatal(err)
	}
	if err = m.SetMember(ctx, o.ID, 2, true, false); err != nil {
		t.Fatal(err)
	}
	loaded, err := ResolveWorkbenchAuthorization(ctx, db, 2, time.Now())
	if err != nil || loaded.OrganizationID != o.ID || !loaded.Allowed {
		t.Fatal(loaded, err)
	}
}

func TestWorkbenchAuthorizationMySQLConcurrentPartialRenewalAndPause(t *testing.T) {
	db := workbenchAuthorizationTestDB(t)
	m := NewWorkbenchOrganizationModel(db)
	ctx := context.Background()
	o := createWorkbenchTestOrganization(t, m, "并发续期暂停")
	enabled, disabled := true, false
	for attempt := 0; attempt < 10; attempt++ {
		if _, err := m.Patch(ctx, o.ID, WorkbenchOrganizationPatch{Enabled: &enabled}); err != nil {
			t.Fatal(err)
		}
		end := o.ExpiresAt.Add(time.Duration(attempt+1) * time.Hour)
		start := make(chan struct{})
		results := make(chan error, 2)
		go func() {
			<-start
			_, err := m.Patch(ctx, o.ID, WorkbenchOrganizationPatch{Enabled: &disabled})
			results <- err
		}()
		go func() {
			<-start
			_, err := m.Patch(ctx, o.ID, WorkbenchOrganizationPatch{ExpiresAt: &end})
			results <- err
		}()
		close(start)
		for i := 0; i < 2; i++ {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		got, err := m.Get(ctx, o.ID)
		if err != nil || got.Enabled || !got.ExpiresAt.Equal(end.Truncate(time.Millisecond)) {
			t.Fatalf("partial update lost: %+v %v", got, err)
		}
	}
}
