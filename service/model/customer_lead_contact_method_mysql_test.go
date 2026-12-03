package model

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

// Each connection owns the entire fixture, including the lead and consent tables.
func newContactMethodFixture(t *testing.T) *CustomerServiceModel {
	t.Helper()
	dsn := os.Getenv("JDLG_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires disposable JDLG_TEST_MYSQL_DSN")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	for _, query := range []string{
		`CREATE TEMPORARY TABLE customer_leads (
			id BIGINT PRIMARY KEY AUTO_INCREMENT, user_id BIGINT, name VARCHAR(64), phone VARCHAR(32), phone_source VARCHAR(32),
			phone_consent_revision BIGINT, wechat VARCHAR(128), enterprise_wechat_contact VARCHAR(128), demand_summary TEXT,
			house_floors VARCHAR(64), house_style VARCHAR(64), land_width VARCHAR(64), land_depth VARCHAR(64), room_requirement VARCHAR(255),
			source VARCHAR(64), session_no VARCHAR(128), source_task_no VARCHAR(128), intent_level VARCHAR(32), status VARCHAR(32),
			assigned_to VARCHAR(64), next_followup_at DATETIME, remark TEXT, identity_type VARCHAR(64), created_at DATETIME, updated_at DATETIME
		) ENGINE=InnoDB`,
		`CREATE TEMPORARY TABLE customer_service_events (
			id BIGINT PRIMARY KEY AUTO_INCREMENT, user_id BIGINT, lead_id BIGINT, session_no VARCHAR(128), event_type VARCHAR(64),
			source VARCHAR(64), source_task_no VARCHAR(128), intent_level VARCHAR(32), demand_summary TEXT, payload JSON, created_at DATETIME
		) ENGINE=InnoDB`,
		`CREATE TEMPORARY TABLE business_contact_consents (
			user_id BIGINT PRIMARY KEY, accepted TINYINT, revision BIGINT, purpose VARCHAR(96), consent_version VARCHAR(40), updated_at DATETIME
		) ENGINE=InnoDB`,
		`CREATE TEMPORARY TABLE user_profiles (user_id BIGINT PRIMARY KEY, identity_type VARCHAR(64))`,
		`CREATE TEMPORARY TABLE user_identities (id BIGINT PRIMARY KEY AUTO_INCREMENT, user_id BIGINT, identity_type VARCHAR(24), identity_key VARCHAR(40))`,
		`INSERT INTO user_identities (user_id,identity_type,identity_key) VALUES (41,'phone','13800000001')`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	return NewCustomerServiceModel(db)
}

func contactMethodInput(method, phone string) *CustomerLeadCreateInput {
	return &CustomerLeadCreateInput{
		UserID: 41, SessionNo: "reader-consultation", Source: "content_reader",
		DemandSummary: "庭院需求", ContactMethod: method, Phone: phone,
	}
}

func assertLeadContact(t *testing.T, db *sql.DB, id int64, source, visible, exported string, revision int64) {
	t.Helper()
	var storedSource, storedPhone, visiblePhone, exportPhone string
	var savedRevision int64
	err := db.QueryRow(`SELECT l.phone_source, l.phone, l.phone_consent_revision, `+CustomerLeadVisiblePhoneSQL("l")+
		", "+CustomerLeadExportablePhoneSQL("l")+` FROM customer_leads l WHERE id=?`, id).
		Scan(&storedSource, &storedPhone, &savedRevision, &visiblePhone, &exportPhone)
	if err != nil {
		t.Fatal(err)
	}
	if storedSource != source || storedPhone != visible || visiblePhone != visible || exportPhone != exported || savedRevision != revision {
		t.Fatalf("unexpected contact state: source=%q revision=%d visible matches=%v export matches=%v stored matches=%v",
			storedSource, savedRevision, visiblePhone == visible, exportPhone == exported, storedPhone == visible)
	}
	detail, err := NewCustomerServiceModel(db).GetLead(id)
	if err != nil || detail.Phone != visible {
		t.Fatalf("management detail does not reflect the current choice: err=%v", err)
	}
}

func TestMySQLOnlineConsultationClearsOlderPhoneAndSurvivesAutomaticWrites(t *testing.T) {
	m := newContactMethodFixture(t)
	if err := m.SetBusinessContactConsent(41, true, "fixture"); err != nil {
		t.Fatal(err)
	}
	id, err := m.CreateLead(contactMethodInput("provided_phone", "13900000002"))
	if err != nil {
		t.Fatal(err)
	}
	assertLeadContact(t, m.DB, id, "user_provided", "13900000002", "13900000002", 0)
	eventID, err := m.CreateEvent(&CustomerServiceEventCreateInput{UserID: 41, LeadID: id, EventType: "lead_submit", DemandSummary: "旧方案咨询"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		saved, err := m.CreateLead(contactMethodInput("online", ""))
		if err != nil || saved != id {
			t.Fatalf("online retry id=%d err=%v", saved, err)
		}
		assertLeadContact(t, m.DB, id, "online_only", "", "", 0)
	}
	draft := contactMethodInput("", "")
	draft.SessionNo = "later-visit-with-an-open-lead"
	if draftID, used, err := m.CreateLeadWithBusinessContact(draft); err != nil || used || draftID != id {
		t.Fatalf("automatic save should preserve online choice, used=%v err=%v", used, err)
	}
	assertLeadContact(t, m.DB, id, "online_only", "", "", 0)
	if _, err := m.CreateLead(contactMethodInput("", "13700000003")); err != nil {
		t.Fatal(err)
	}
	assertLeadContact(t, m.DB, id, "online_only", "", "", 0)
	result, err := m.ConvertTrackingLead(contactMethodInput("", ""), &CustomerServiceEventCreateInput{UserID: 41, EventType: "tracking_lead_created"}, false)
	if err != nil || !result.Existed || result.LeadID != id {
		t.Fatalf("conversion %+v err=%v", result, err)
	}
	assertLeadContact(t, m.DB, id, "online_only", "", "", 0)
	var history string
	if err := m.DB.QueryRow("SELECT demand_summary FROM customer_service_events WHERE id=? AND lead_id=?", eventID, id).Scan(&history); err != nil || history != "旧方案咨询" {
		t.Fatalf("historical request missing: %v", err)
	}
	if _, err := m.DB.Exec("DROP TEMPORARY TABLE user_identities"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.DB.Exec("CREATE TEMPORARY TABLE user_identities (unavailable INT)"); err != nil {
		t.Fatal(err)
	}
	if _, used, err := m.CreateLeadWithBusinessContact(contactMethodInput("", "")); err != nil || used {
		t.Fatalf("an online preference must save without consulting the account phone, used=%v err=%v", used, err)
	}
	if _, err := m.CreateLead(contactMethodInput("provided_phone", "")); err == nil {
		t.Fatal("an incomplete callback request must not replace an online preference")
	}
	assertLeadContact(t, m.DB, id, "online_only", "", "", 0)
}

func TestMySQLExplicitCallbackReplacesPriorNumberAndMissingGrantFallsBackOnline(t *testing.T) {
	m := newContactMethodFixture(t)
	id, err := m.CreateLead(contactMethodInput("provided_phone", "13900000002"))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetBusinessContactConsent(41, true, "fixture"); err != nil {
		t.Fatal(err)
	}
	saved, used, err := m.CreateLeadWithBusinessContact(contactMethodInput("account_phone", ""))
	if err != nil || saved != id || !used {
		t.Fatalf("account choice id=%d used=%v err=%v", saved, used, err)
	}
	assertLeadContact(t, m.DB, id, "account_bound", "13800000001", "", 1)
	if _, err := m.CreateLead(contactMethodInput("", "13900000002")); err != nil {
		t.Fatal(err)
	}
	assertLeadContact(t, m.DB, id, "account_bound", "13800000001", "", 1)
	if _, err := m.CreateLead(contactMethodInput("online", "")); err != nil {
		t.Fatal(err)
	}
	assertLeadContact(t, m.DB, id, "online_only", "", "", 0)
	if _, err := m.CreateLead(contactMethodInput("provided_phone", "13700000003")); err != nil {
		t.Fatal(err)
	}
	assertLeadContact(t, m.DB, id, "user_provided", "13700000003", "13700000003", 0)
	if _, err := m.CreateLead(contactMethodInput("", "13900000002")); err != nil {
		t.Fatal(err)
	}
	assertLeadContact(t, m.DB, id, "user_provided", "13700000003", "13700000003", 0)
	if err := m.SetBusinessContactConsent(41, false, "fixture"); err != nil {
		t.Fatal(err)
	}
	saved, used, err = m.CreateLeadWithBusinessContact(contactMethodInput("account_phone", ""))
	if err != nil || saved != id || used {
		t.Fatalf("unavailable account choice id=%d used=%v err=%v", saved, used, err)
	}
	assertLeadContact(t, m.DB, id, "online_only", "", "", 0)
}

func TestMySQLConcurrentOnlineConsultationAndAutosaveShareOneOpenLead(t *testing.T) {
	dsn := os.Getenv("JDLG_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("requires disposable JDLG_TEST_MYSQL_DSN")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal("invalid MySQL test DSN")
	}
	if cfg.Net != "tcp" || !strings.HasPrefix(cfg.Addr, "127.0.0.1:") || !strings.Contains(cfg.DBName, "test") {
		t.Skip("concurrent fixture requires a disposable loopback test schema")
	}
	// Connection-local temporary tables cannot test InnoDB lock ordering.
	// Multiple connections share only this generated test schema.
	admin, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := "jdlg_contact_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec("CREATE DATABASE `" + schema + "` CHARACTER SET utf8mb4"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec("DROP DATABASE `" + schema + "`"); err != nil {
			t.Errorf("fixture cleanup: %v", err)
		}
	}()
	cfg.DBName = schema
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m := NewCustomerServiceModel(db)
	if err := m.InitTable(); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"CREATE TABLE user_profiles(user_id BIGINT PRIMARY KEY, identity_type VARCHAR(64)) ENGINE=InnoDB",
		"CREATE TABLE user_identities(id BIGINT PRIMARY KEY AUTO_INCREMENT,user_id BIGINT,identity_type VARCHAR(24),identity_key VARCHAR(40)) ENGINE=InnoDB",
		"INSERT INTO user_identities(user_id,identity_type,identity_key) VALUES(41,'phone','13800000001')",
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.SetBusinessContactConsent(41, true, "fixture"); err != nil {
		t.Fatal(err)
	}
	const n = 12
	type result struct {
		id  int64
		err error
	}
	start := make(chan struct{})
	results := make(chan result, n)
	for i := 0; i < n; i++ {
		go func(online bool) {
			<-start
			var id int64
			var err error
			if online {
				id, err = m.CreateLead(contactMethodInput("online", ""))
			} else {
				id, _, err = m.CreateLeadWithBusinessContact(contactMethodInput("", ""))
			}
			results <- result{id, err}
		}(i%2 == 0)
	}
	close(start)
	var first int64
	for i := 0; i < n; i++ {
		res := <-results
		if res.err != nil {
			t.Errorf("concurrent save: %v", res.err)
			continue
		}
		if first == 0 {
			first = res.id
		}
		if res.id != first {
			t.Errorf("one business session produced distinct lead IDs")
		}
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM customer_leads WHERE user_id=41").Scan(&count); err != nil || count != 1 {
		t.Fatalf("stored leads=%d, expected one, err=%v", count, err)
	}
	assertLeadContact(t, db, first, "online_only", "", "", 0)
}
