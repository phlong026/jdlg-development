package route

import (
	"context"
	"testing"

	"service/model"
)

func TestCertificationDashboardRefundMySQL(t *testing.T) {
	f, deps := certificationRefundFixture(t)
	for _, init := range []func() error{
		model.NewAITaskModel(f.db).InitTable,
		model.NewAIVideoTaskModel(f.db).InitTable,
		model.NewUserRedisModel(f.db, nil).InitStonesColumn,
	} {
		if err := init(); err != nil {
			t.Fatal(err)
		}
	}
	RegisterDashboardManagementRoutes(f.router.Group("/stats"), f.users, nil)

	check := func(stage string, count float64, hint string) {
		t.Helper()
		todo := certResult(t, f.certGet("/stats/dashboard/todo", ""), 200)
		items, ok := todo["items"].([]any)
		if !ok || len(items) == 0 {
			t.Fatalf("%s: missing dashboard items", stage)
		}
		item, ok := items[0].(map[string]any)
		if !ok || item["key"] != "certifications" || item["count"] != count || item["hint"] != hint {
			t.Errorf("%s: todo = %+v, want %v (%s)", stage, item, count, hint)
		}
		overview := certResult(t, f.certGet("/stats/dashboard/overview", ""), 200)
		if got := overview["pending_certifications"]; got != count {
			t.Errorf("%s: overview = %v, want %v", stage, got, count)
		}
	}
	f.exec(t, "INSERT INTO certification_applications(id,user_id,type,real_name,id_card_no,aliyun_passed,status) VALUES(2,2,'enterprise','other','test',1,'pending_review')")
	check("before refund", 2, "设计师 1 条 · 企业 1 条")
	if err := settleVerifiedRefundReceipt(context.Background(), deps, certificationRefund()); err != nil {
		t.Fatal(err)
	}
	check("frozen", 1, "设计师 0 条 · 企业 1 条")
	if err := f.cert.ResolveRefund(1, 42, "已确认原单退款"); err != nil {
		t.Fatal(err)
	}
	check("resolved", 1, "设计师 0 条 · 企业 1 条")
	f.exec(t, "UPDATE certification_applications SET status='approved' WHERE id=2")
	check("no actionable reviews", 0, "设计师 0 条 · 企业 0 条")
}
