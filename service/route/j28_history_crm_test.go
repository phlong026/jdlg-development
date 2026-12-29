package route

import (
	"net/http"
	"testing"
)

// 未拿到回执时，撤权、跨应用身份和意向的更新必须一并盖过等待重试的旧批次。
func TestJ28CRMWithdrawalAfterLostAcknowledgementKeepsHistoryAndNewIdentityMySQL(t *testing.T) {
	requests := make(chan crmDeliveryRequest, 5)
	db := crmDeliveryFixture(t, func(w http.ResponseWriter, req crmDeliveryRequest) {
		requests <- req
		if req.SourceRevision == 1 {
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		crmAcceptDelivery(w, req)
	})
	crmExecute(t, db, "INSERT INTO customer_lead_followups(lead_id) VALUES(9),(9)")
	crmSendBatch(t, db)
	first := crmNextRequest(t, requests)
	if first.Phone == "" || first.SourceRevision != 1 || len(first.History) != 2 {
		t.Fatal("unexpected first delivery")
	}
	crmExecute(t, db, "UPDATE customer_leads SET phone_source='online_only',intent_level='medium',identity_type='业主' WHERE id=9")
	crmExecute(t, db, "UPDATE users SET unionid='wx-updated' WHERE id=7")
	crmExecute(t, db, "INSERT INTO customer_lead_followups(lead_id) VALUES(9)")
	crmSendBatch(t, db)
	current := crmNextRequest(t, requests)
	if current.SourceRevision <= first.SourceRevision || current.Phone != "" || current.Intent != "medium" || current.IdentityType != "业主" || current.UnionID != "wx-updated" {
		t.Fatal("withdrawal or updated identity was lost after an unacknowledged delivery")
	}
	if len(current.History) != 3 || current.History[0].ExternalID != "1" || current.History[1].ExternalID != "2" || current.History[2].ExternalID != "3" {
		t.Fatal("unacknowledged follow-ups were skipped or reordered")
	}
	crmSendBatch(t, db)
	if len(requests) != 0 {
		t.Fatal("accepted history was replayed")
	}
}
