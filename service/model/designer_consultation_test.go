package model

import (
	"context"
	"testing"
)

func TestMySQLDesignerConsultationIsolatedByCustomerAndDesigner(t *testing.T) {
	m := newContactMethodFixture(t)
	db := m.DB
	var err error
	if err = m.SetBusinessContactConsent(41, true, "fixture"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"CREATE TEMPORARY TABLE users (id BIGINT PRIMARY KEY, user_type VARCHAR(24), status VARCHAR(16))",
		"INSERT INTO users VALUES (41,'miniprogram','active'),(71,'miniprogram','active'),(72,'miniprogram','active'),(73,'miniprogram','banned'),(74,'miniprogram','active')",
		"INSERT INTO user_profiles VALUES (71,'设计师',1),(72,'设计师',1),(74,'设计师',0),(41,'乡墅业主',0)",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	request := func(actor, designer int64, duplicate bool) int64 {
		t.Helper()
		id, existed, err := m.CreateDesignerConsultation(context.Background(), actor, designer, "甲")
		if id <= 0 || err != nil || existed != duplicate {
			t.Fatalf("id=%d existed=%v err=%v", id, existed, err)
		}
		return id
	}
	a := request(41, 71, false)
	b := request(41, 72, false)
	other := request(42, 71, false)
	if a == b || a == other || request(41, 71, true) != a {
		t.Fatal("A/B, account separation or retry failure")
	}
	// A platform-only request has no phone. It must neither inherit a grant
	// nor overwrite the user's independent generic contact choice.
	assertLeadContact(t, db, a, "online_only", "", "", 0)
	if ready, err := m.AccountPhoneContactReady(context.Background(), 41); err != nil || !ready {
		t.Fatalf("independent account readiness changed: %v %v", ready, err)
	}
	general, err := m.CreateLead(&CustomerLeadCreateInput{UserID: 41, Source: "customer_service", DemandSummary: "general"})
	if err != nil || general == a || general == b {
		t.Fatalf("generic enquiry changed designer request: %d %v", general, err)
	}
	if request(41, 72, true) != b {
		t.Fatal("generic request consumed designer B")
	}
	if _, err = db.Exec("UPDATE customer_leads SET status='contacted', assigned_to='operator' WHERE id=?", a); err != nil {
		t.Fatal(err)
	}
	if request(41, 71, true) != a {
		t.Fatal("contacted request reassigned")
	}
	var n int
	if err = db.QueryRow("SELECT COUNT(*) FROM customer_leads WHERE id=? AND source='designer_request' AND session_no='designer:71' AND assigned_to='operator' AND status='contacted' AND phone='' AND phone_source='online_only' AND demand_summary LIKE '%甲%71%'", a).Scan(&n); err != nil || n != 1 {
		t.Fatalf("bad persisted contact state %d %v", n, err)
	}
	if err = db.QueryRow("SELECT COUNT(*) FROM customer_service_events WHERE lead_id=? AND event_type IN ('lead_submit','consultation_request_submitted')", a).Scan(&n); err != nil || n != 2 {
		t.Fatalf("submission count=%d %v", n, err)
	}
	for _, id := range []int64{41, 73, 74, 75} {
		if _, _, err := m.CreateDesignerConsultation(context.Background(), 41, id, "不可用"); err == nil {
			t.Fatalf("invalid designer %d accepted", id)
		}
	}
	if _, err = db.Exec("UPDATE customer_leads SET status='converted' WHERE id=?", a); err != nil {
		t.Fatal(err)
	}
	if request(41, 71, false) == a {
		t.Fatal("closed request was overwritten")
	}
}
