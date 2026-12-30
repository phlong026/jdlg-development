package route

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"service/internal/testmysql"
	"service/model"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
)

func consultationFixture(t *testing.T) (*sql.DB, *gin.Engine) {
	t.Helper()
	db := testmysql.Open(t, "TEMPLATE_BUDGET_MYSQL_TEST_DSN")
	leads := model.NewCustomerServiceModel(db)
	templates := model.NewTemplateModel(db)
	for _, init := range []func() error{templates.InitTable, templates.InitBudgetTable, leads.InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	for _, query := range []string{
		`CREATE TABLE user_profiles(user_id BIGINT PRIMARY KEY,identity_type VARCHAR(80))`,
		`CREATE TABLE users(id BIGINT PRIMARY KEY,user_type VARCHAR(80))`,
		`CREATE TABLE user_identities(id BIGINT PRIMARY KEY,user_id BIGINT,identity_type VARCHAR(64),identity_key VARCHAR(128))`,
		`INSERT INTO user_identities VALUES(1,41,'phone','13800000001')`,
		`INSERT INTO users VALUES(1,'management'),(2,'management')`,
		`CREATE TABLE management_access(user_id BIGINT PRIMARY KEY,scope VARCHAR(40),enabled TINYINT,version INT)`,
		`INSERT INTO management_access VALUES (1,'platform_admin',1,1),(2,'crm_only',1,1)`,
		`INSERT INTO templates (id,name,category,description,thumbnail,preview_url,images,price,status,publish_scope,creator)
    VALUES (987,'新宋式案例','villa','','','/new.jpg','[]',68,'published','square','admin')`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	r := newBudgetConsultationRouter()
	RegisterCustomerServiceRoutes(r.Group("/api"), leads)
	auth := r.Group("/api/v1/management", sessions.Sessions("test", cookie.NewStore([]byte("fixture-cookie-key-32-byte-local"))), func(c *gin.Context) {
		id := int64(1)
		if c.GetHeader("X-Fixture-Role") == "crm_only" {
			id = 2
		}
		sessions.Default(c).Set("user_id", id)
	}, AuthRequired, ManagementAccessRequired(model.NewUserModel(db)))
	RegisterTemplateManagementRoutes(auth, templates, nil, nil, nil, nil)
	RegisterCustomerLeadManagementRoutes(auth, leads)
	return db, r
}

func templateConsultationBody(session string) map[string]any {
	return map[string]any{
		"session_no": session, "source": "template_budget", "contact_method": "online", "demand_summary": "客户需求",
		"payload": map[string]any{"template_budget": map[string]any{
			"template_id": 987, "image_index": 0, "image_url": "https://api.jiadilingguang.com/new.jpg", "question": "能加露台吗？",
		}},
	}
}

func assertConsultationRows(t *testing.T, db *sql.DB, leads, submitted, proofs int) {
	t.Helper()
	for query, want := range map[string]int{
		"SELECT COUNT(*) FROM customer_leads":                                                            leads,
		"SELECT COUNT(*) FROM customer_service_events WHERE event_type='lead_submit'":                    submitted,
		"SELECT COUNT(*) FROM customer_service_events WHERE event_type='consultation_request_submitted'": proofs,
	} {
		var got int
		if err := db.QueryRow(query).Scan(&got); err != nil || got != want {
			t.Fatalf("%s: got %d want %d (%v)", query, got, want, err)
		}
	}
}

func TestTemplateBudgetMySQLAtomicConsultation(t *testing.T) {
	db, r := consultationFixture(t)
	body := templateConsultationBody("session-1")
	for _, failedEvent := range []string{"lead_submit", "consultation_request_submitted"} {
		if _, err := db.Exec("CREATE TRIGGER fail_event BEFORE INSERT ON customer_service_events FOR EACH ROW BEGIN IF NEW.event_type='" + failedEvent + "' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture event unavailable'; END IF; END"); err != nil {
			t.Fatal(err)
		}
		budgetConsultationRequest(t, r, budgetConsultationPath, body, 500)
		assertConsultationRows(t, db, 0, 0, 0)
		if _, err := db.Exec("DROP TRIGGER fail_event"); err != nil {
			t.Fatal(err)
		}
	}
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 200)
	assertConsultationRows(t, db, 1, 1, 1)
	if _, err := db.Exec("CREATE TRIGGER fail_event BEFORE INSERT ON customer_service_events FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture outage'"); err != nil {
		t.Fatal(err)
	}
	next := templateConsultationBody("session-2")
	next["contact_method"] = "provided_phone"
	next["phone"] = "13800000002"
	budgetConsultationRequest(t, r, budgetConsultationPath, next, 500)
	var session, phone string
	if err := db.QueryRow("SELECT session_no,phone FROM customer_leads").Scan(&session, &phone); err != nil || session != "session-1" || phone != "" {
		t.Fatalf("failed update changed previous lead: session=%s %v", session, err)
	}
	assertConsultationRows(t, db, 1, 1, 1)
}

func TestTemplateBudgetMySQLIdempotentConsultation(t *testing.T) {
	db, r := consultationFixture(t)
	body := templateConsultationBody("repeat-1")
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(4)
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 8)
	for range 8 {
		go func() {
			<-start
			req := httptest.NewRequest(http.MethodPost, budgetConsultationPath, bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			r.ServeHTTP(res, req)
			results <- res
		}()
	}
	close(start)
	for range 8 {
		res := <-results
		if res.Code != 200 || strings.Contains(res.Body.String(), "_template_command_digest") || !strings.Contains(res.Body.String(), `"contact_method":"online"`) || !strings.Contains(res.Body.String(), `"id":1`) {
			t.Errorf("concurrent retry: %d %s", res.Code, res.Body.String())
		}
	}
	assertConsultationRows(t, db, 1, 1, 1)
	body["contact_method"] = "account_phone"
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 409)
	body["contact_method"] = "online"
	body["payload"].(map[string]any)["template_budget"].(map[string]any)["question"] = "能加车库吗？"
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 409)
	for _, session := range []string{"", " ", strings.Repeat("s", 129)} {
		budgetConsultationRequest(t, r, budgetConsultationPath, templateConsultationBody(session), 400)
	}
	provided := templateConsultationBody("repeat-2")
	provided["contact_method"] = "provided_phone"
	provided["phone"] = "13800000002"
	budgetConsultationRequest(t, r, budgetConsultationPath, provided, 200)
	provided["phone"] = "13800000003"
	budgetConsultationRequest(t, r, budgetConsultationPath, provided, 409)
	// 响应丢失后 即使模板发生变化也返回原回执，不回写旧偏好。
	if _, err := db.Exec("UPDATE templates SET status='archived' WHERE id=987"); err != nil {
		t.Fatal(err)
	}
	budgetConsultationRequest(t, r, budgetConsultationPath, templateConsultationBody("repeat-1"), 200)
	var session, phone string
	if err := db.QueryRow("SELECT session_no,phone FROM customer_leads").Scan(&session, &phone); err != nil || session != "repeat-2" || phone != "13800000002" {
		t.Fatalf("replay changed contact preference: session=%s %v", session, err)
	}
	assertConsultationRows(t, db, 1, 2, 2)
}

func TestTemplateBudgetMySQLConsultationConsent(t *testing.T) {
	db, r := consultationFixture(t)
	account := templateConsultationBody("account-1")
	account["contact_method"] = "account_phone"
	budgetConsultationRequest(t, r, budgetConsultationPath, account, 200)
	assertPhone := func(method, phone string) {
		t.Helper()
		var actual, source string
		if err := db.QueryRow("SELECT phone,phone_source FROM customer_leads WHERE user_id=41").Scan(&actual, &source); err != nil || phone != actual || method != source {
			t.Fatalf("wrong method %s want %s (%v)", source, method, err)
		}
	}
	assertPhone("online_only", "")
	if _, err := db.Exec("UPDATE business_contact_consents SET accepted=1, revision=1 WHERE user_id=41"); err != nil {
		t.Fatal(err)
	}
	budgetConsultationRequest(t, r, budgetConsultationPath, account, 200)
	assertPhone("online_only", "")
	account["session_no"] = "account-2"
	budgetConsultationRequest(t, r, budgetConsultationPath, account, 200)
	assertPhone("account_bound", "13800000001")
	budgetConsultationRequest(t, r, budgetConsultationPath, templateConsultationBody("account-3"), 200)
	assertPhone("online_only", "")
	assertConsultationRows(t, db, 1, 3, 3)
}

func TestTemplateBudgetMySQLConsultationHistory(t *testing.T) {
	db, r := consultationFixture(t)
	budgetConsultationRequest(t, r, budgetConsultationPath, templateConsultationBody("first"), 200)
	if _, err := db.Exec("INSERT INTO customer_leads(user_id) VALUES(42)"); err != nil {
		t.Fatal(err)
	}
	rows := strings.Repeat("(41,1,'lead_submit','template_budget','{}'),", 40)
	if _, err := db.Exec("INSERT INTO customer_service_events(user_id,lead_id,event_type,source,payload) VALUES " + rows +
		"(42,1,'lead_submit','template_budget','{}'),(41,2,'lead_submit','template_budget','{}'),(41,1,'lead_submit','content_reader','{}'),(41,1,'other','template_budget','{}')"); err != nil {
		t.Fatal(err)
	}
	get := func(path, role, method string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/management/"+path, nil)
		req.Header.Set("X-Fixture-Role", role)
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("history %s: %d expected %d %s", path, res.Code, want, res.Body.String())
		}
		return res.Body.Bytes()
	}
	const path = "customer-leads/1/template-consultations"
	for _, method := range []string{"GET", "PUT"} {
		get("templates/budget-config", "crm_only", method, 403)
	}
	get(path, "crm_only", "GET", 403)
	get(path+"?before_id=0", "", "GET", 400)
	get(path+"?before_id=abc", "", "GET", 400)
	get("customer-leads/99/template-consultations", "", "GET", 404)
	var cursor int64
	for page, n := range []int{20, 20, 1} {
		url := path
		if cursor > 0 {
			url += fmt.Sprintf("?before_id=%d", cursor)
		}
		raw := get(url, "", "GET", 200)
		var reply struct {
			Data struct {
				List []model.CustomerServiceEvent `json:"list"`
				Next int64                        `json:"next_before_id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &reply); err != nil || len(reply.Data.List) != n {
			t.Fatalf("page %d length=%d %v", page, len(reply.Data.List), err)
		}
		for _, event := range reply.Data.List {
			if event.UserID != 41 || event.LeadID != 1 || event.EventType != "lead_submit" || event.Source != "template_budget" || (cursor > 0 && event.ID >= cursor) {
				t.Fatalf("invalid order or scope: %+v", event)
			}
			cursor = event.ID
		}
		if page < 2 && reply.Data.Next != cursor || page == 2 && reply.Data.Next != 0 {
			t.Fatalf("page %d cursor %d", page, reply.Data.Next)
		}
		if page == 2 && len(reply.Data.List[0].Payload) != 2 {
			t.Fatalf("internal receipt data leaked: %s", raw)
		}
	}
}
