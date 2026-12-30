package route

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"service/internal/testmysql"
	"service/model"
)

func TestTemplateBudgetMySQLConsultationTimeline(t *testing.T) {
	db := testmysql.Open(t, "TEMPLATE_BUDGET_MYSQL_TEST_DSN")
	templates := model.NewTemplateModel(db)
	leads := model.NewCustomerServiceModel(db)
	for _, init := range []func() error{templates.InitTable, templates.InitBudgetTable, leads.InitTable} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	for _, query := range []string{
		`CREATE TABLE users(id BIGINT PRIMARY KEY,user_type VARCHAR(32),username VARCHAR(80))`,
		`CREATE TABLE user_profiles(user_id BIGINT PRIMARY KEY,identity_type VARCHAR(64),nickname VARCHAR(80),designer_visible TINYINT,avatar VARCHAR(255),service_title VARCHAR(100),designer_bio TEXT,specialty_styles TEXT)`,
		`INSERT INTO users VALUES (51,'miniprogram','wx_internal'),(52,'miniprogram','隐藏设计师'),(53,'miniprogram','没有资料'),(54,'admin','管理员'),(55,'miniprogram','设计师'),(56,'miniprogram','陈工')`,
		`INSERT INTO user_profiles(user_id,nickname,designer_visible,avatar,service_title) VALUES
   (51,' 方工 ',1,'https://static.jiadilingguang.com/51.jpg','乡墅服务'),
   (52,'林工',0,'https://static.jiadilingguang.com/52.jpg','乡墅服务'),
   (53,'没有资料',1,'',''),
   (54,'管理员',1,'https://static.jiadilingguang.com/54.jpg','乡墅服务'),
   (55,'微信用户',1,'https://static.jiadilingguang.com/55.jpg','乡墅服务')`,
		`INSERT INTO templates (id,name,category,description,thumbnail,preview_url,images,price,status,publish_scope,creator) VALUES
    (987,'新宋式案例','villa','','','https://static.jiadilingguang.com/new.jpg','[]',68,'published','square','admin'),
    (188,'图册案例','villa','','','https://static.jiadilingguang.com/book.jpg','[]',39,'published','square','admin')`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	m := model.TemplateBudgetMaster{ID: "A", Name: "新中式", FloorCount: 3, FootprintArea: 142, BuildingArea: 380, BasementType: "全地下室", RoofType: "坡屋顶", FacadeStyle: "真石漆", WindowStandard: "标准型"}
	book := m
	catalogPrice := 3960000.0
	book.ID = "B"
	book.Name = "图册"
	book.CatalogPrice = &catalogPrice
	cfg := model.TemplateBudgetConfig{Masters: []model.TemplateBudgetMaster{m, book}, Bindings: map[string]string{"987": "A", "188": "B"}, Rates: map[string]float64{}}
	publish := func(revision int64) {
		t.Helper()
		if _, err := templates.UpdateTemplateBudget(t.Context(), 7, model.TemplateBudgetChange{Action: "save", Config: &cfg, Revision: &revision}); err != nil {
			t.Fatal(err)
		}
		revision++
		if _, err := templates.UpdateTemplateBudget(t.Context(), 7, model.TemplateBudgetChange{Action: "publish", Revision: &revision}); err != nil {
			t.Fatal(err)
		}
	}
	publish(0)
	cfg.Rates["全地下室"] = 1800
	delete(cfg.Bindings, "987")
	publish(2)
	leadID, err := leads.CreateLead(&model.CustomerLeadCreateInput{UserID: 41, DemandSummary: "既有咨询", Source: "customer_service"})
	if err != nil {
		t.Fatal(err)
	}
	// 老线索已有 100 条以上事件，销售仍须能看到刚提交的咨询。
	rows := strings.TrimSuffix(strings.Repeat(fmt.Sprintf("(41,%d,'welcome_shown'),", leadID), 105), ",")
	if _, err := db.Exec("INSERT INTO customer_service_events(user_id,lead_id,event_type) VALUES " + rows); err != nil {
		t.Fatal(err)
	}
	r := newBudgetConsultationRouter()
	RegisterCustomerServiceRoutes(r.Group("/api"), leads)
	RegisterPublicCustomerServiceRoutes(r.Group("/api"), leads)
	RegisterCustomerLeadManagementRoutes(r.Group("/api/management"), leads)
	getLatest := func() (model.CustomerLead, map[string]any) {
		t.Helper()
		res := httptest.NewRecorder()
		r.ServeHTTP(res, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/management/customer-leads/%d", leadID), nil))
		var result struct {
			Data struct {
				Lead   model.CustomerLead           `json:"lead"`
				Events []model.CustomerServiceEvent `json:"events"`
			} `json:"data"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil || res.Code != 200 {
			t.Fatalf("management detail %d: %s (%v)", res.Code, res.Body.String(), err)
		}
		events := result.Data.Events
		if len(events) != 100 || events[98].EventType != "lead_submit" || events[99].EventType != "consultation_request_submitted" || events[98].ID >= events[99].ID {
			t.Fatalf("latest consultation missing or out of order among %d events", len(events))
		}
		submit := events[98]
		if submit.LeadID != leadID || submit.UserID != 41 || submit.Source != "template_budget" || submit.DemandSummary != result.Data.Lead.DemandSummary || submit.Payload["contact_method"] != "online" {
			t.Fatalf("lead/event mismatch: %+v", submit)
		}
		return result.Data.Lead, submit.Payload["template_budget"].(map[string]any)
	}
	input := m.EstimateInput()
	input.FootprintArea = 150
	input.BuildingArea = 400
	input.WindowStandard = "品质型"
	input.Province = "福建省"
	input.City = "泉州市"
	packet := map[string]any{"template_id": 987, "image_index": 0, "image_url": "https://static.jiadilingguang.com/new.jpg", "version": 2, "input": &input,
		"question": "能保留露台吗？", "estimate_amount": 0.01, "reference_amount": 0.02, "catalog_price": 1}
	body := map[string]any{"event_type": "welcome_shown", "demand_summary": "伪造价格", "contact_method": "online", "source": "template_budget", "session_no": "test-consult", "payload": map[string]any{"template_budget": packet}}
	budgetConsultationRequest(t, r, "/api/customer-service/events/anonymous", body, 400)
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 400)
	packet["version"] = 1
	input.StructureType = "钢结构"
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 400)
	input.StructureType = "框架结构"
	packet["preferred_designer_name"] = "伪造姓名"
	for _, invalid := range []any{0, -1, nil, 51.5, "51", 52, 53, 54, 55, 88} {
		packet["preferred_designer_id"] = invalid
		budgetConsultationRequest(t, r, budgetConsultationPath, body, 400)
	}
	if _, err := db.Exec("UPDATE customer_leads SET assigned_to='原负责人' WHERE id=?", leadID); err != nil {
		t.Fatal(err)
	}
	packet["preferred_designer_id"] = 51
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 200)
	lead, snap := getLatest()
	if snap["preferred_designer_id"] != float64(51) || snap["preferred_designer_name"] != "方工" || !strings.Contains(lead.DemandSummary, "意向设计师：方工") || strings.Contains(lead.DemandSummary, "伪造姓名") || lead.AssignedTo != "原负责人" {
		t.Fatalf("unverified designer or unintended reassignment: lead=%+v snap=%+v", lead, snap)
	}
	body["session_no"] = "test-consult-book"
	if _, err := db.Exec("UPDATE user_profiles SET designer_visible=0 WHERE user_id=51"); err != nil {
		t.Fatal(err)
	}
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 400)
	delete(packet, "preferred_designer_id")
	if lead.Source != "template_budget" || lead.Phone != "" || lead.UserID != 41 || !strings.Contains(lead.DemandSummary, "第1张") || !strings.Contains(lead.DemandSummary, "883575") || !strings.Contains(lead.DemandSummary, "能保留露台吗？") {
		t.Fatalf("lead summary and attribution: %+v", lead)
	}
	if snap["version"] != float64(1) || snap["master_name"] != "新中式" || snap["reference_amount"] != float64(809865) || snap["estimate_amount"] != float64(883575) || snap["catalog_price"] != nil || snap["input"].(map[string]any)["city"] != "泉州市" {
		t.Fatalf("incorrect estimate or submitted amounts trusted: %+v", snap)
	}
	packet["template_id"] = 188
	packet["image_url"] = "https://static.jiadilingguang.com/book.jpg"
	packet["version"] = 2
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 200)
	lead, snap = getLatest()
	if snap["preferred_designer_id"] != nil || snap["preferred_designer_name"] != nil || strings.Contains(lead.DemandSummary, "意向设计师") || lead.AssignedTo != "原负责人" {
		t.Fatalf("platform arrangement retained an old preference: lead=%+v snap=%+v", lead, snap)
	}
	if snap["catalog_price"] != catalogPrice || snap["reference_amount"] != float64(809865+14200*.945) || snap["estimate_amount"] != float64(883575+15000*.945) || !strings.Contains(lead.DemandSummary, "3960000") {
		t.Fatalf("catalog price confused with project estimate: %+v", snap)
	}
	body["session_no"] = "test-consult-unpriced"
	if _, err := db.Exec("UPDATE templates SET status='archived' WHERE id=188"); err != nil {
		t.Fatal(err)
	}
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 400)
	// 未附预算也能选择有公开作品的设计师，旧模板的相对路径按详情页规则核对。
	if _, err := db.Exec("UPDATE templates SET creator_user_id=56, preview_url='/new.jpg' WHERE id=987"); err != nil {
		t.Fatal(err)
	}
	delete(packet, "input")
	delete(packet, "version")
	packet["template_id"] = 987
	packet["preferred_designer_id"] = 56
	packet["image_url"] = "https://api.jiadilingguang.com/new.jpg"
	budgetConsultationRequest(t, r, budgetConsultationPath, body, 200)
	lead, snap = getLatest()
	if snap["preferred_designer_name"] != "陈工" || snap["version"] != nil || snap["estimate_amount"] != nil || snap["image_url"] != packet["image_url"] || lead.AssignedTo != "原负责人" {
		t.Fatalf("unpriced template consultation changed routing or lost preference: lead=%+v snap=%+v", lead, snap)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM customer_leads WHERE user_id=41").Scan(&n); err != nil || n != 1 {
		t.Fatalf("open lead duplicated: %d %v", n, err)
	}
}
