package route

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"service/config"
	"service/model"
)

func TestCertificationRefundResolutionMySQL(t *testing.T) {
	f, deps := certificationRefundFixture(t)
	f.review(t, "approve", 200)
	const path = "/platform/certification-applications/1/resolve-refund"
	admin := f.router.Group("/platform", sessions.Sessions("admin", cookie.NewStore([]byte("local-test"))), func(c *gin.Context) {
		sessions.Default(c).Set("user_id", int64(42))
		c.Set("management.access", managementAccess{Enabled: true, Scope: "platform_admin"})
	}, AuthRequired)
	RegisterCertificationManagementRoutes(admin, f.cert, f.users, f.profiles)
	if w := f.post("/admin/certification-applications/1/resolve-refund", `{"resolution_note":"no access"}`); w.Code != 403 {
		t.Fatal("implicit access allowed")
	}
	const input = `{"resolution_note":"退款已核对，旧资格保持冻结"}`
	if w := f.post(path, input); w.Code != 409 {
		t.Fatalf("unrefunded resolution: %d", w.Code)
	}
	if err := settleVerifiedRefundReceipt(context.Background(), deps, certificationRefund()); err != nil {
		t.Fatal(err)
	}
	if w := f.post(path, `{"resolution_note":"   "}`); w.Code != 400 {
		t.Fatal("missing note accepted")
	}
	next := &model.CertificationApplication{UserID: 1, Type: "designer", RealName: "fixture", IDCardNo: "test", Status: "pending_payment", AliyunPassed: true}
	if err := f.cert.CreateWithVirtualPaymentOrder(next, newCertificationQuote(1, "cert_designer", 245)); err == nil {
		t.Fatal("pending refund allowed another charge")
	}
	f.exec(t, "CREATE TRIGGER block_close BEFORE UPDATE ON support_tickets FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='injected'")
	if w := f.post(path, input); w.Code != 500 || strings.Contains(w.Body.String(), "injected") {
		t.Fatalf("close failure: %d", w.Code)
	}
	f.check(t, "SELECT status FROM support_tickets", "open")
	f.check(t, "SELECT refund_resolved_by FROM certification_applications WHERE id=1", "0")
	f.exec(t, "DROP TRIGGER block_close")
	// A generic ticket close is not a certification decision.
	f.exec(t, "UPDATE support_tickets SET status='closed',resolution_note='prior note'")
	if err := f.cert.CreateWithVirtualPaymentOrder(next, newCertificationQuote(1, "cert_designer", 245)); err == nil {
		t.Fatal("generic ticket close allowed another charge")
	}
	result := make(chan int, 6)
	for i := 0; i < 6; i++ {
		go func() { result <- f.post(path, input).Code }()
	}
	wins := 0
	for i := 0; i < 6; i++ {
		switch code := <-result; code {
		case 200:
			wins++
		case 409:
		default:
			t.Errorf("resolution status: %d", code)
		}
	}
	if wins != 1 {
		t.Fatalf("got %d resolutions", wins)
	}
	f.check(t, checkDecision, "approved:42:checked:1")
	f.check(t, checkEligibility, "0:1")
	f.check(t, "SELECT CONCAT(refund_review,':',refund_resolved_by) FROM certification_applications WHERE id=1", "1:42")
	f.check(t, `SELECT COUNT(*) FROM support_tickets WHERE status='closed' AND closed_at IS NOT NULL AND resolution_note LIKE 'prior note%' AND JSON_UNQUOTE(JSON_EXTRACT(source_payload,'$.resolution.note'))='退款已核对，旧资格保持冻结'`, "1")
	if err := settleVerifiedRefundReceipt(context.Background(), deps, certificationRefund()); err != nil {
		t.Fatal(err)
	}
	f.check(t, "SELECT COUNT(*) FROM support_tickets", "1")
	status := certResult(t, f.certGet("/mini/certification/status", ""), 200)
	if status["user_id"] != float64(1) {
		t.Errorf("missing signed-in account")
	}
	for _, scope := range []string{"admin", "platform"} {
		result := certResult(t, f.certGet("/"+scope+"/certification-applications/1", ""), 200)
		detail, ok := result["application"].(map[string]any)
		if !ok || detail["refund_resolved"] != true {
			t.Fatal("missing refund resolution")
		}
		note, hasNote := detail["refund_resolution_note"]
		if scope == "platform" && note != "退款已核对，旧资格保持冻结" || scope == "admin" && hasNote {
			t.Errorf("resolution visibility %s", scope)
		}
	}
	if status["status"] != "refund_resolved" || status["can_withdraw"] != false || status["has_refund_review"] != false {
		t.Fatalf("invalid resolved projection %v", status)
	}
	for _, q := range []struct {
		s    string
		want int
	}{{"refund_review", 0}, {"approved", 0}, {"refund_resolved", 1}} {
		rows, count, err := f.cert.List(q.s, "", 10, 0)
		if err != nil || int(count) != q.want || len(rows) != q.want {
			t.Errorf("queue %s: %v %v", q.s, count, err)
		}
	}
	if err := f.cert.CreateWithVirtualPaymentOrder(next, newCertificationQuote(1, "cert_designer", 245)); err != nil {
		t.Fatal(err)
	}
	if app, err := f.cert.GetLatestByUser(1); err != nil || app.ID != next.ID || app.AllowsWithdrawal() {
		t.Fatal("old approval blocked new application or restored funds")
	}
	f.check(t, "SELECT COUNT(*) FROM user_orders", "2")
	f.check(t, "SELECT COUNT(*) FROM user_orders WHERE status='pending'", "1")
	f.review(t, "approve", 400)
}

func TestCertificationHistoricalReverificationMySQL(t *testing.T) {
	f, deps := certificationRefundFixture(t)
	f.review(t, "approve", 200)
	f.exec(t, "UPDATE certification_applications SET aliyun_passed=0 WHERE id=1")
	f.exec(t, "UPDATE users SET can_withdraw=0 WHERE id=1")
	var calls int
	mode := "unavailable"
	group := f.router.Group("/recover", func(c *gin.Context) { c.Set("code_session", &model.CodeSession{UserID: 1}) })
	registerCertificationRoutes(group, &config.Config{}, deps, func(ctx context.Context, a *model.CertificationApplication) (bool, string, error) {
		calls++
		if a.RealName != "fixture" || a.IDCardNo != "test" || a.UserID != 1 {
			t.Fatal("untrusted subject")
		}
		switch mode {
		case "unavailable":
			return false, "", errors.New("private error")
		case "mismatch":
			return false, "private mismatch", nil
		case "race":
			f.exec(t, "UPDATE certification_applications SET real_name='changed' WHERE id=1")
		case "refund":
			if err := settleVerifiedRefundReceipt(ctx, deps, certificationRefund()); err != nil {
				t.Fatal(err)
			}
		}
		return true, "", nil
	})
	const path = "/recover/certification/reverify"
	const input = `{"application_id":1,"consent":true}`
	post := func(body string, want int) {
		t.Helper()
		w := f.post(path, body)
		if w.Code != want || strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "fixture") {
			t.Fatalf("got %d want %d", w.Code, want)
		}
	}
	f.exec(t, "UPDATE certification_applications SET user_id=2")
	post(input, 404)
	f.exec(t, "UPDATE certification_applications SET user_id=1")
	post(`{"application_id":1}`, 400)
	post(`{"application_id":1,"consent":true,"real_name":"other"}`, 400)
	post(`{"application_id":1,"consent":false,"consent":true}`, 400)
	post(`{"application_id":1,"consent":false,"CONSENT":true}`, 400)
	if calls != 0 {
		t.Fatal("unexpected provider call")
	}
	post(input, 503)
	mode = "mismatch"
	post(input, 400)
	mode = "race"
	post(input, 409)
	f.exec(t, "UPDATE certification_applications SET real_name='fixture'")
	mode = "ok"
	f.exec(t, "CREATE TRIGGER stop_verify_audit BEFORE INSERT ON support_tickets FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='injected'")
	post(input, 500)
	f.check(t, checkEligibility, "0:1")
	f.check(t, "SELECT aliyun_passed FROM certification_applications WHERE id=1", "0")
	f.exec(t, "DROP TRIGGER stop_verify_audit")
	post(input, 200)
	f.check(t, checkEligibility, "1:1")
	f.check(t, checkDecision, "approved:42:checked:1")
	f.check(t, "SELECT COUNT(*) FROM support_tickets WHERE status='closed' AND source_type='certification_reverify' AND source_id='1' AND JSON_UNQUOTE(JSON_EXTRACT(source_payload,'$.outcome'))='passed'", "1")
	n := calls
	post(input, 409)
	if calls != n {
		t.Fatal("duplicate verification")
	}
	f.exec(t, "UPDATE certification_applications SET aliyun_passed=0")
	mode = "refund"
	post(input, 409)
	n = calls
	post(input, 409)
	if calls != n {
		t.Fatal("verified frozen approval")
	}
	f.check(t, checkEligibility, "0:1")
	f.check(t, "SELECT COUNT(*) FROM user_orders", "1")
}

func TestCertificationResolvedDirectoryMySQL(t *testing.T) {
	db, r := designerPageFixture(t)
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE certification_applications SET refund_review=1,refund_resolved_by=42 WHERE user_id=3")
	check := func(status string, want int64) {
		t.Helper()
		n, err := queryDesignerManagementCount(db, designerManagementFilters{CertificationStatus: status, Keyword: "designer3 "})
		if err != nil || n != want {
			t.Errorf("queue %s: got %d want %d (%v)", status, n, want, err)
		}
	}
	check("refund_review", 0)
	check("refund_resolved", 1)
	exec("INSERT INTO certification_applications(user_id,type,status,aliyun_passed) VALUES(3,'designer','pending_payment',1)")
	check("refund_resolved", 0)
	check("pending_payment", 1)
	exec("UPDATE certification_applications SET refund_review=1 WHERE user_id=6")
	exec("UPDATE certification_applications SET aliyun_passed=0 WHERE user_id=9")
	for _, page := range []string{"1", "2"} {
		body := designerRequest(t, r, "?page_size=50&page="+page)
		for _, s := range []string{"refund_review", "refund_resolved", "verification_required"} {
			if strings.Contains(string(body), s) {
				t.Errorf("private state %s on public directory", s)
			}
		}
	}
}

func TestCertificationReverifyRaceMySQL(t *testing.T) {
	f, _ := certificationRefundFixture(t)
	f.review(t, "approve", 200)
	f.exec(t, "UPDATE certification_applications SET aliyun_passed=0")
	f.exec(t, "UPDATE users SET can_withdraw=0")
	start := make(chan struct{}, 2)
	allow := make(chan struct{})
	call := func(ctx context.Context, a *model.CertificationApplication) (bool, string, error) {
		start <- struct{}{}
		select {
		case <-allow:
			return true, "", nil
		case <-ctx.Done():
			return false, "", ctx.Err()
		}
	}
	verify := func() error { return f.cert.Reverify(context.Background(), 1, 1, call) }
	done := make(chan error, 2)
	go func() { done <- verify() }()
	select {
	case <-start:
	case <-time.After(3 * time.Second):
		close(allow)
		t.Fatal("provider not called")
	}
	go func() { done <- verify() }()
	select {
	case err := <-done:
		if err == nil {
			t.Error("second verification was accepted")
		}
	case <-start:
		t.Error("duplicate provider call")
	case <-time.After(3 * time.Second):
		t.Error("transaction lock held across external call")
	}
	close(allow)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	f.check(t, checkEligibility, "1:1")
	f.check(t, "SELECT COUNT(*) FROM support_tickets WHERE source_type='certification_reverify'", "1")
}

func TestCertificationResolvedHistoryOrderMySQL(t *testing.T) {
	f := newCertificationFixture(t, true)
	f.seed(t, 1, "rejected")
	f.seed(t, 2, "approved")
	f.exec(t, "UPDATE certification_applications SET refund_review=1,refund_resolved_by=42 WHERE id=2")
	for _, want := range []string{"refund_resolved", "pending_payment", "rejected"} {
		if want == "pending_payment" {
			f.seed(t, 3, "pending_payment")
		}
		if want == "rejected" {
			f.exec(t, "UPDATE certification_applications SET status='rejected' WHERE id=3")
		}
		app, err := f.cert.LatestAndSync(1)
		if err != nil || app.EffectiveStatus() != want {
			t.Errorf("latest status %s wanted %s: %v", app.EffectiveStatus(), want, err)
		}
	}
}
