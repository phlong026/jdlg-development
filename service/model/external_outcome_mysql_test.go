package model

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestExternalOutcomeRecoveryMySQL(t *testing.T) {
	db := agentDrawTestDB(t, true)
	ctx := t.Context()
	if err := NewAIVideoStudioStore(db).InitTables(); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []struct{ file, name string }{{"phase3_notifications", "mini_notifications"}, {"phase3_notifications", "mini_notification_deliveries"}, {"phase3_content_import", "content_import_jobs"}} {
		b, err := os.ReadFile("../sql/" + table.file + "_up.sql")
		if err != nil {
			t.Fatal(err)
		}
		start := "CREATE TABLE IF NOT EXISTS " + table.name + " ("
		_, after, ok := strings.Cut(string(b), start)
		if !ok {
			t.Fatal("missing migration")
		}
		stmt, _, _ := strings.Cut(after, ";")
		exec(start + stmt)
	}
	inspect := func(kind, tenant, id string) ExternalOutcome {
		t.Helper()
		page, err := InspectExternalOutcomes(ctx, db, OutcomeQuery{Kind: kind, Tenant: tenant, ID: id, Limit: 10})
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != id {
			t.Fatalf("%s/%s: %#v %v", kind, id, page, err)
		}
		raw, _ := json.Marshal(page)
		for _, marker := range []string{"private-value", "https://", "lease_token", "unsent:"} {
			if strings.Contains(string(raw), marker) {
				t.Fatalf("sensitive field leaked: %s", marker)
			}
		}
		return page.Items[0]
	}
	store := NewAIDrawStore(db)
	task := agentDrawFixtureCreate(t, store, agentDrawFixtureGuard(t, db, 1), 2)
	if row := inspect("draw", "", task.TaskNo); row.Dispatch != "not_sent" || row.Action != "worker" {
		t.Errorf("queue %+v", row)
	}
	if _, err := store.BeginDispatch(ctx, task.TaskNo); err != nil {
		t.Fatal(err)
	}
	if row := inspect("draw", "", task.TaskNo); row.Dispatch != "possible" || row.Action != "verify" {
		t.Errorf("unknown draw %+v", row)
	}
	for _, raw := range []string{`{"external_task_id":"up1"}`, `{"external_task_ids":["up1","up2"],"external_task_id":"up2"}`} {
		if _, err := store.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, ReceiptOnly: true, ProviderCode: "laozhang", ResultPayload: json.RawMessage(raw)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Settle(ctx, AIDrawSettlement{TaskNo: task.TaskNo, Status: "uncertain", ErrorCode: "poll_unavailable"}); err != nil {
		t.Fatal(err)
	}
	row := inspect("draw", "", task.TaskNo)
	if row.Dispatch != "acknowledged" || row.Action != "verify" || !slices.Equal(row.Upstream, []string{"up1", "up2"}) {
		t.Errorf("lost receipt %+v", row)
	}
	current, err := store.GetOwned(ctx, 1, task.TaskNo)
	if err != nil || current.StonesUsed != 40 || current.DispatchState != "uncertain" {
		t.Fatal("inspection changed charge or task")
	}
	exec(`INSERT INTO ai_video_studio_tasks(id,batch_id,user_id,item_index,status,external_id,result_url,next_poll_at) VALUES
 ('v1','b',1,1,'uncertain','',NULL,NULL),('v2','b',1,2,'uncertain','up2',NULL,DATE_ADD(NOW(),INTERVAL 1 HOUR)),('v3','b',1,3,'running','up3','https://private-value',NULL),('v4','b',1,4,'completed','up4','https://private-value',NULL)`)
	if r := inspect("video", "", "v1"); r.Action != "verify" || r.Dispatch != "possible" {
		t.Errorf("lost ACK %+v", r)
	}
	if r := inspect("video", "", "v2"); r.Action != "poll" || r.NextCheckMS <= r.UpdatedMS {
		t.Errorf("poll %+v", r)
	}
	if r := inspect("video", "", "v3"); r.Action != "resume_result" || !r.HasResult {
		t.Errorf("result %+v", r)
	}
	if r := inspect("video", "", "v4"); r.Action != "closed" || r.NextCheckMS != 0 {
		t.Errorf("terminal %+v", r)
	}
	exec("UPDATE ai_video_studio_tasks SET status='succeeded' WHERE id='v4'")
	if r := inspect("video", "", "v4"); r.Action != "closed" || r.Dispatch != "acknowledged" || r.NextCheckMS != 0 {
		t.Errorf("legacy terminal %+v", r)
	}
	exec("UPDATE ai_video_studio_tasks SET stable_media_id='m4', result_url=NULL WHERE id='v4'")
	if r := inspect("video", "", "v4"); r.Action != "closed" || r.Dispatch != "acknowledged" || !r.HasResult || r.NextCheckMS != 0 {
		t.Errorf("legacy stable media terminal %+v", r)
	}
	for _, tenant := range []string{"a", "b"} {
		exec(`INSERT INTO content_import_jobs(tenant_id,import_id,actor_id,owner_id,idempotency_key,semantics_hash,source_url,platform,rights,status,request_sent,resolution_json,created_at,updated_at)
 VALUES (?,'import1',2,'owner','private-value','abc','https://private-value','wechat','self','resolving',?,NULL,UTC_TIMESTAMP(),UTC_TIMESTAMP())`, tenant, tenant == "a")
	}
	exec("UPDATE content_import_jobs SET lease_until=UTC_TIMESTAMP()-INTERVAL 1 MINUTE")
	if r := inspect("import", "a", "import1"); r.Dispatch != "possible" || r.Action != "verify" {
		t.Errorf("paid import %+v", r)
	}
	if r := inspect("import", "b", "import1"); r.Dispatch != "not_sent" || r.Action != "worker" {
		t.Errorf("new import %+v", r)
	}
	exec("UPDATE content_import_jobs SET status='downloading',resolution_json='private-value' WHERE tenant_id='a'")
	if r := inspect("import", "a", "import1"); r.Action != "resume_result" || !r.HasResult {
		t.Errorf("snapshot %+v", r)
	}
	t.Run("historical_review", func(t *testing.T) {
		// #135 keeps the interrupted receipt and snapshot intact. A stale
		// lease must never make these records resumable by the new inspector.
		for _, status := range []string{"review", "reconciled", "removed"} {
			exec("UPDATE content_import_jobs SET status=? WHERE tenant_id='a'", status)
			page, err := InspectExternalOutcomes(ctx, db, OutcomeQuery{Kind: "import", Tenant: "a", Limit: 1})
			if err != nil {
				t.Fatal(err)
			}
			row := inspect("import", "a", "import1")
			if status == "review" {
				if row.Action != "verify" || !row.HasResult || len(page.Items) != 1 || page.Items[0].ID != row.ID || page.Items[0].Action != "verify" {
					t.Errorf("held import missing from manual review: %+v %+v", row, page)
				}
			} else if row.Action != "closed" || row.NextCheckMS != 0 || len(page.Items) != 0 {
				t.Errorf("closed import still pending: %+v %+v", row, page)
			}
		}
	})
	for _, id := range []string{"n1", "n2", "n3"} {
		exec("INSERT INTO mini_notifications(tenant_id,notification_id,event_id,recipient_id,kind,title,body,route_key,created_at) VALUES ('a',?,?,7,'browse','private-value','private-value','key',UTC_TIMESTAMP())", id, id)
	}
	exec(`INSERT INTO mini_notification_deliveries(tenant_id,delivery_id,notification_id,recipient_id,channel,status,binding_version,lease_token,lease_until,provider_msg_id,created_at,updated_at) VALUES
 ('a','d1','n1',7,'wx','processing',1,'private-value',UTC_TIMESTAMP(),'',UTC_TIMESTAMP(),UTC_TIMESTAMP()),
 ('a','d2','n2',7,'wx','processing',1,'unsent:abcdef1234567890abcdef1234567890',UTC_TIMESTAMP()+INTERVAL 5 MINUTE,'',UTC_TIMESTAMP(),UTC_TIMESTAMP()),
 ('a','d3','n3',7,'wx','unknown',1,NULL,NULL,'msg3',UTC_TIMESTAMP(),UTC_TIMESTAMP())`)
	if r := inspect("notice", "a", "d1"); r.Action != "verify" || r.Dispatch == "not_sent" {
		t.Errorf("unmarked %+v", r)
	}
	if r := inspect("notice", "a", "d2"); r.Action != "worker" || r.NextCheckMS <= r.UpdatedMS {
		t.Errorf("new lease %+v", r)
	}
	for _, token := range []string{"unsent:ABCDEF1234567890abcdef1234567890", "unsent:private-value", "unsent:abcdef1234567890abcdef123456789z", "UNSENT:abcdef1234567890abcdef1234567890"} {
		exec("UPDATE mini_notification_deliveries SET lease_token=? WHERE delivery_id='d2'", token)
		if r := inspect("notice", "a", "d2"); r.Action != "verify" || r.Dispatch == "not_sent" {
			t.Fatal("invalid lease token must never prove unsent")
		}
	}
	if r := inspect("notice", "a", "d3"); r.Action != "verify" || !slices.Equal(r.Upstream, []string{"msg3"}) {
		t.Errorf("unknown message %+v", r)
	}
	var seen []string
	q := OutcomeQuery{Kind: "video", Limit: 2}
	for {
		page, err := InspectExternalOutcomes(ctx, db, q)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range page.Items {
			seen = append(seen, r.ID)
		}
		if page.After == "" {
			break
		}
		if page.After <= q.After {
			t.Fatal("cursor failed to advance")
		}
		q.After = page.After
	}
	if !slices.Equal(seen, []string{"v1", "v2", "v3"}) {
		t.Errorf("paging %+v", seen)
	}
	for _, q := range []OutcomeQuery{{Kind: "notice", Limit: 1}, {Kind: "video", Tenant: "a", Limit: 1}, {Kind: "wrong", Limit: 1}, {Kind: "draw", Limit: 101}, {Kind: "import", Tenant: "a", Limit: 1, After: "x", ID: "y"}} {
		if _, err := InspectExternalOutcomes(ctx, db, q); err == nil {
			t.Error("invalid inspection allowed")
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := InspectExternalOutcomes(cancelled, db, OutcomeQuery{Kind: "video", Limit: 1}); err == nil {
		t.Error("cancelled read accepted")
	}
}

func TestExternalOutcomeContradictoryEvidenceNeverAuthorizesWork(t *testing.T) {
	for _, raw := range []string{`{}`, `{"agent_storage":null}`, `{"external_task_id":"a","external_task_ids":["b","a","a"]}`, `{"execution_meta":{"external_task_id":"existing"}}`, `{"error_code":"provider_outcome_unknown"}`, `invalid`} {
		row := ExternalOutcome{Status: "pending"}
		row.classify("draw", true, "", raw)
		if row.Action != "verify" {
			t.Errorf("existing result treated as a clean queue: %s", raw)
		}
	}
	for _, s := range []string{"submitted", "failed", "unknown_legacy"} {
		row := ExternalOutcome{Status: s}
		row.classify("draw", false, "", `{"error_code":"provider_outcome_unknown"}`)
		if row.Action != "verify" {
			t.Errorf("unresolved upstream cost erased by %s", s)
		}
	}
}
