package route

import "testing"

func TestCertificationDesignerAccessMySQL(t *testing.T) {
	f := newCertificationFixture(t, false)
	const path = "/mini/certification/status"
	check := func(wantDesigner, wantWithdraw, wantRefund bool, wantID float64) {
		t.Helper()
		state := certResult(t, f.certGet(path, ""), 200)
		if state["can_use_designer"] != wantDesigner || state["can_withdraw"] != wantWithdraw ||
			state["has_refund_review"] != wantRefund || state["application_id"] != wantID {
			t.Errorf("designer=%v withdraw=%v refund=%v application=%v, want %t %t %t %v",
				state["can_use_designer"], state["can_withdraw"], state["has_refund_review"], state["application_id"],
				wantDesigner, wantWithdraw, wantRefund, wantID)
		}
	}
	f.seed(t, 1, "approved")
	f.exec(t, "UPDATE certification_applications SET user_id=2 WHERE id=1")
	check(false, false, false, 0)
	f.seed(t, 2, "approved")
	f.exec(t, "UPDATE certification_applications SET identity_type=' 设计师 ' WHERE id=2")
	f.seed(t, 3, "approved")
	f.exec(t, "UPDATE certification_applications SET type='enterprise',identity_type='企业主' WHERE id=3")
	check(true, true, false, 3)
	f.exec(t, "UPDATE certification_applications SET refund_review=1 WHERE id=2")
	check(false, true, true, 3)
	f.exec(t, "UPDATE certification_applications SET refund_resolved_by=42 WHERE id=2")
	check(false, true, false, 3)
	f.exec(t, "UPDATE certification_applications SET refund_review=0,refund_resolved_by=0,aliyun_passed=0 WHERE id=2")
	check(false, true, false, 3)
	f.exec(t, "UPDATE certification_applications SET aliyun_passed=1,identity_type='施工队' WHERE id=2")
	check(false, true, false, 3)
	f.exec(t, "UPDATE certification_applications SET identity_type='设计师',status='pending_review' WHERE id=2")
	check(false, true, false, 3)
	f.exec(t, "UPDATE certification_applications SET status='approved' WHERE id=2")
	f.exec(t, "UPDATE certification_applications SET refund_review=1 WHERE id=3")
	check(true, true, true, 2)
}
