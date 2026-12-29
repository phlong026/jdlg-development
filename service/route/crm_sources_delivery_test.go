package route

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"service/internal/testmysql"
	"service/model"
)

type crmDeliveryRequest struct {
	ExternalID                                                                          string
	SourceRevision                                                                      int64
	Name, Wechat, Phone, Intent, UnionID, IdentityType, SubmittedBy, Channel, CreatedAt string
	History                                                                             []struct{ ExternalID string }
}

func crmExecute(t *testing.T, db *sql.DB, stmt string) {
	t.Helper()
	if _, err := db.Exec(stmt); err != nil {
		t.Fatal(err)
	}
}

func crmDeliveryFixture(t *testing.T, handler func(http.ResponseWriter, crmDeliveryRequest)) *sql.DB {
	t.Helper()
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	if err := model.NewCustomerServiceModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	schema, err := os.ReadFile("../sql/customer_lead_crm_delivery_up.sql")
	if err != nil {
		t.Fatal(err)
	}
	create := string(schema)
	crmExecute(t, db, create[strings.Index(create, "CREATE TABLE"):strings.Index(create, ";\n")])
	crmExecute(t, db, "CREATE TABLE users(id BIGINT PRIMARY KEY, unionid VARCHAR(64))")
	crmExecute(t, db, "INSERT INTO users VALUES(7,'wx-a'),(8,'wx-b')")
	crmExecute(t, db, "INSERT INTO customer_leads(id,user_id,name,wechat,phone,phone_source,intent_level) VALUES(9,7,'甲','乙|丙','13800001111','user_provided','high')")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/internal/management/v1/ingest/miniprogram" {
			t.Errorf("unexpected bridge request %s %s", r.Method, r.URL.Path)
		}
		var req crmDeliveryRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		handler(w, req)
	}))
	t.Cleanup(server.Close)
	t.Setenv("CRM_BRIDGE_URL", server.URL)
	t.Setenv("CRM_BRIDGE_KEY", "0123456789abcdef0123456789abcdef")
	t.Setenv("CRM_BRIDGE_AUDIENCE", "crm-test")
	return db
}

func crmAcceptDelivery(w http.ResponseWriter, req crmDeliveryRequest) {
	_ = json.NewEncoder(w).Encode(map[string]any{"customerId": "crm-customer", "externalId": req.ExternalID, "sourceRevision": req.SourceRevision})
}
func crmNextRequest(t *testing.T, requests <-chan crmDeliveryRequest) crmDeliveryRequest {
	t.Helper()
	select {
	case req := <-requests:
		return req
	case <-time.After(3 * time.Second):
		t.Fatal("expected CRM request did not arrive")
		return crmDeliveryRequest{}
	}
}

func crmSendBatch(t *testing.T, db *sql.DB) {
	t.Helper()
	if err := syncCRMLeads(db); err != nil {
		t.Fatal(err)
	}
}

func TestCRMDeliveryReplaysIndividualChangesAndFiltersPhone(t *testing.T) {
	requests := make(chan crmDeliveryRequest, 16)
	db := crmDeliveryFixture(t, func(w http.ResponseWriter, req crmDeliveryRequest) { requests <- req; crmAcceptDelivery(w, req) })
	for n, tc := range []struct {
		mutation string
		valid    func(crmDeliveryRequest) bool
	}{
		{"", func(r crmDeliveryRequest) bool {
			return r.Phone == "13800001111" && r.Intent == "high" && r.UnionID == "wx-a"
		}},
		{"UPDATE customer_leads SET intent_level='low'", func(r crmDeliveryRequest) bool { return r.Intent == "low" }},
		{"UPDATE users SET unionid='wx-b' WHERE id=7", func(r crmDeliveryRequest) bool { return r.UnionID == "wx-b" }},
		{"UPDATE customer_leads SET user_id=8", func(r crmDeliveryRequest) bool { return r.SubmittedBy == "8" }},
		{"UPDATE customer_leads SET source='share_tracking'", func(r crmDeliveryRequest) bool { return r.Channel == "share_tracking" }},
		{"UPDATE customer_leads SET identity_type='设计师'", func(r crmDeliveryRequest) bool { return r.IdentityType == "设计师" }},
		{"UPDATE customer_leads SET phone_source='account_bound'", func(r crmDeliveryRequest) bool { return r.Phone == "" }},
		{"UPDATE users SET unionid=NULL WHERE id=8", func(r crmDeliveryRequest) bool { return r.UnionID == "" && r.Phone == "" }},
		{"UPDATE customer_leads SET name='甲|乙',wechat='丙'", func(r crmDeliveryRequest) bool { return r.Name == "甲|乙" && r.Wechat == "丙" && r.Phone == "" }},
		{"UPDATE customer_leads SET created_at='2025-01-01 12:00:00'", func(r crmDeliveryRequest) bool { return strings.HasPrefix(r.CreatedAt, "2025-01-01") }},
	} {
		if tc.mutation != "" {
			crmExecute(t, db, tc.mutation)
		}
		crmSendBatch(t, db)
		select {
		case req := <-requests:
			if !tc.valid(req) || req.ExternalID != "9" {
				t.Fatalf("step %d invalid projection", n)
			}
		default:
			t.Fatalf("step %d missed incremental delivery: %s", n, tc.mutation)
		}
		crmSendBatch(t, db)
		if len(requests) != 0 {
			t.Fatalf("step %d duplicated delivery", n)
		}
	}
	crmExecute(t, db, "UPDATE customer_leads SET phone='13888888888'")
	crmSendBatch(t, db)
	if len(requests) != 0 {
		t.Fatal("non-exportable account phone entered checkpoint")
	}
}

func TestCRMDeliveryLostAckAndReturnToPriorValue(t *testing.T) {
	requests := make(chan crmDeliveryRequest, 8)
	db := crmDeliveryFixture(t, func(w http.ResponseWriter, req crmDeliveryRequest) {
		requests <- req
		if req.Phone == "" {
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		crmAcceptDelivery(w, req)
	})
	crmSendBatch(t, db)
	a := crmNextRequest(t, requests)
	crmExecute(t, db, "UPDATE customer_leads SET phone_source='online_only'")
	crmSendBatch(t, db)
	b := crmNextRequest(t, requests)
	crmSendBatch(t, db)
	if len(requests) != 0 {
		t.Fatal("retry ignored backoff")
	}
	crmExecute(t, db, "UPDATE customer_lead_crm_delivery SET next_attempt_at=NULL")
	crmSendBatch(t, db)
	retry := crmNextRequest(t, requests)
	if b.SourceRevision != retry.SourceRevision {
		t.Fatal("same payload must keep retry revision")
	}
	crmExecute(t, db, "UPDATE customer_leads SET phone_source='user_provided'")
	crmSendBatch(t, db)
	select {
	case again := <-requests:
		if a.SourceRevision <= 0 || b.SourceRevision <= a.SourceRevision || again.SourceRevision <= b.SourceRevision {
			t.Fatal("revision did not increase across A-B-A")
		}
	default:
		t.Fatal("accepted but unacknowledged intermediate value suppressed the latest delivery")
	}
}

func TestCRMDeliveryRequiresMatchingReceiptBeforeAdvancingHistory(t *testing.T) {
	requests := make(chan crmDeliveryRequest, 8)
	count := 0
	db := crmDeliveryFixture(t, func(w http.ResponseWriter, req crmDeliveryRequest) {
		count++
		requests <- req
		switch count {
		case 1:
			_, _ = w.Write([]byte(`{"customerId":"legacy"}`))
			return
		case 2:
			req.ExternalID = "10"
		case 3:
			req.SourceRevision++
		}
		crmAcceptDelivery(w, req)
	})
	crmExecute(t, db, "INSERT INTO customer_lead_followups(lead_id) VALUES(9),(9),(9),(9),(9),(9)")
	for i, want := range []int{0, 0, 0, 5, 6} {
		crmExecute(t, db, "UPDATE customer_lead_crm_delivery SET next_attempt_at=NULL")
		crmSendBatch(t, db)
		var cursor int
		if err := db.QueryRow("SELECT history_cursor FROM customer_lead_crm_delivery WHERE lead_id=9").Scan(&cursor); err != nil {
			t.Fatal(err)
		}
		if want != cursor {
			t.Fatalf("attempt %d cursor=%d want=%d", i, cursor, want)
		}
		select {
		case req := <-requests:
			if (i < 4 && (len(req.History) != 5 || req.History[0].ExternalID != "1")) || (i == 4 && (len(req.History) != 1 || req.History[0].ExternalID != "6")) {
				t.Fatal("wrong history batch")
			}
		default:
			t.Fatalf("missing history request %d", i)
		}
	}
}

func TestCRMDeliveryReplaysConsentWithdrawalWithoutExposingBoundPhone(t *testing.T) {
	requests := make(chan crmDeliveryRequest, 5)
	db := crmDeliveryFixture(t, func(w http.ResponseWriter, req crmDeliveryRequest) { requests <- req; crmAcceptDelivery(w, req) })
	crmExecute(t, db, "INSERT INTO business_contact_consents(user_id,accepted,revision) VALUES(7,1,1)")
	crmExecute(t, db, "UPDATE customer_leads SET phone_source='account_bound',phone_consent_revision=1")
	crmSendBatch(t, db)
	first := crmNextRequest(t, requests)
	if first.Phone != "" {
		t.Fatal("bound phone exported on grant")
	}
	crmExecute(t, db, "UPDATE business_contact_consents SET accepted=0,revision=2")
	crmSendBatch(t, db)
	revoked := crmNextRequest(t, requests)
	if revoked.SourceRevision <= first.SourceRevision || revoked.Phone != "" {
		t.Fatal("withdrawal must invalidate the old delivery without sending the bound number")
	}
	crmExecute(t, db, "UPDATE business_contact_consents SET accepted=1,revision=3")
	crmSendBatch(t, db)
	if again := crmNextRequest(t, requests); again.Phone != "" {
		t.Fatal("re-grant exposed the old bound phone")
	}
}

func TestCRMDeliveryEquivalentIntentDoesNotAllocateAnotherRevision(t *testing.T) {
	requests := make(chan crmDeliveryRequest, 5)
	db := crmDeliveryFixture(t, func(w http.ResponseWriter, req crmDeliveryRequest) { requests <- req; crmAcceptDelivery(w, req) })
	crmSendBatch(t, db)
	crmNextRequest(t, requests)
	crmExecute(t, db, "UPDATE customer_leads SET intent_level=' HiGh '")
	crmSendBatch(t, db)
	if len(requests) != 0 {
		t.Fatal("unchanged normalized intent should not allocate another revision")
	}
}

func TestCRMDeliverySupersededReceiptCannotRewindOrDelayNewerRevision(t *testing.T) {
	for _, lateError := range []bool{false, true} {
		requests := make(chan crmDeliveryRequest, 3)
		release := make(chan struct{})
		db := crmDeliveryFixture(t, func(w http.ResponseWriter, req crmDeliveryRequest) {
			requests <- req
			if req.SourceRevision == 1 {
				select {
				case <-release:
				case <-time.After(5 * time.Second):
					w.WriteHeader(500)
					return
				}
				if lateError {
					w.WriteHeader(503)
					return
				}
			}
			crmAcceptDelivery(w, req)
		})
		done := make(chan error, 1)
		go func() { done <- syncCRMLeads(db) }()
		first := crmNextRequest(t, requests)
		crmExecute(t, db, "UPDATE customer_leads SET phone_source='online_only'")
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		next, err := prepareCRMDelivery(ctx, db, 9)
		cancel()
		close(release)
		if err != nil || next == nil || next.revision <= first.SourceRevision {
			t.Fatalf("cannot prepare newer revision during HTTP: %v", err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		var pending bool
		if err := db.QueryRow("SELECT customer_id='' AND pending_hash<>'' AND next_attempt_at IS NULL AND attempts=0 FROM customer_lead_crm_delivery WHERE lead_id=9").Scan(&pending); err != nil || !pending {
			t.Fatalf("late receipt wrote a newer checkpoint: %v", err)
		}
		crmSendBatch(t, db)
		if retry := crmNextRequest(t, requests); retry.SourceRevision != next.revision || retry.Phone != "" {
			t.Fatal("must retry only the new filtered snapshot")
		}
	}
}

func TestCRMDeliveryUpgradePreservesHistoryCursor(t *testing.T) {
	requests := make(chan crmDeliveryRequest, 2)
	db := crmDeliveryFixture(t, func(w http.ResponseWriter, req crmDeliveryRequest) { requests <- req; crmAcceptDelivery(w, req) })
	crmExecute(t, db, "ALTER TABLE customer_lead_crm_delivery DROP COLUMN source_revision,DROP COLUMN pending_hash,DROP COLUMN pending_source_hash")
	crmExecute(t, db, "INSERT INTO customer_lead_followups(lead_id) VALUES(9),(9),(9)")
	crmExecute(t, db, "INSERT INTO customer_lead_crm_delivery(lead_id,customer_id,history_cursor,source_hash) VALUES(9,'crm-customer',2,'legacy')")
	migration, err := os.ReadFile("../sql/customer_lead_crm_revision_up.sql")
	if err != nil {
		t.Fatal(err)
	}
	crmExecute(t, db, string(migration))
	crmSendBatch(t, db)
	req := crmNextRequest(t, requests)
	if req.SourceRevision != 1 || len(req.History) != 1 || req.History[0].ExternalID != "3" {
		t.Fatal("upgrade reset history cursor or failed to replay prior projection")
	}
}
