package route

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"service/contentimport"
	"service/internal/testmysql"
	"service/tracking"
)

func reviewExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}

// Build a real receipt via SaveImportedDraft, then give it a historical ID.
// Its signature must continue to describe the original input after edits.
func historicalImport(t *testing.T, status string) (*sql.DB, *contentimport.SQLStore, ImportReconciliation) {
	t.Helper()
	return historicalPlatform(t, status, contentimport.Douyin)
}

func historicalPlatform(t *testing.T, status string, platform contentimport.Platform) (*sql.DB, *contentimport.SQLStore, ImportReconciliation) {
	t.Helper()
	ctx := t.Context()
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	testmysql.Apply(t, db, "share_tracking_up.sql", "phase3_content_import_up.sql", "phase3_content_import_history_up.sql", "phase3_import_reconciliation_up.sql", "phase3_import_reconciliation_up.sql")
	for _, q := range []string{
		"CREATE TABLE users (id BIGINT PRIMARY KEY,user_type VARCHAR(32),status VARCHAR(32),merge_status VARCHAR(32))",
		"CREATE TABLE workbench_organization_members (id BIGINT PRIMARY KEY,user_id BIGINT,organization_id BIGINT,enabled BOOLEAN,updated_at DATETIME)",
		"CREATE TABLE workbench_organizations (id BIGINT PRIMARY KEY,name VARCHAR(64),enabled BOOLEAN,starts_at_ms BIGINT,expires_at_ms BIGINT,unlimited_seats BOOLEAN,purchased_seats INT)",
		"INSERT INTO users VALUES(7,'miniprogram','active','normal'),(21,'management','active','normal'),(22,'management','active','normal'),(31,'management','active','normal'),(32,'management','active','normal')",
		"CREATE TABLE management_access(user_id BIGINT PRIMARY KEY,scope VARCHAR(32),enabled BOOLEAN,version BIGINT)",
		"INSERT INTO management_access VALUES(21,'platform_admin',1,1),(22,'platform_admin',1,1),(31,'platform_admin',1,1),(32,'platform_admin',1,1)",
		"INSERT INTO workbench_organization_members VALUES(1,7,2,TRUE,NOW())",
		"INSERT INTO workbench_organizations VALUES(2,'org',TRUE,0,4102444800000,FALSE,3)",
	} {
		reviewExec(t, db, q)
	}
	scope, err := loadMiniTrackingMaterialScope(ctx, db, "tenant-a", 7)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := contentimport.NewSQLStore(db, scope.Tenant)
	if err != nil {
		t.Fatal(err)
	}
	req := contentimport.Request{Tenant: scope.Tenant, Actor: 7, Owner: "designer-7", Key: "import-key-001", Platform: contentimport.Douyin, URL: "https://v.douyin.com/example", Rights: "own"}
	req.Platform = platform
	cdn := "https://img.douyinpic.com/first.png"
	if platform == contentimport.Xiaohongshu {
		req.URL = "https://www.xiaohongshu.com/explore/0123456789abcdef01234567"
		cdn = "https://sns-webpic-qc.xhscdn.com/first.png"
	} else if platform == contentimport.Channels {
		req.URL = "https://channels.weixin.qq.com/s/abc"
		cdn = "https://mmbiz.qpic.cn/first.png"
	}
	j, err := jobs.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	j.Tenant, j.Actor, j.Key, j.Rights = req.Tenant, req.Actor, req.Key, req.Rights
	doc := contentimport.Document{Source: contentimport.Source{Platform: req.Platform, ID: "12345", SourceURL: req.URL, Title: "导入原题", Media: []contentimport.RemoteMedia{{Kind: "image", ID: "first", URL: cdn}}}, Body: tracking.ArticleDocument{Schema: 1, Blocks: []tracking.ArticleBlock{{Kind: "image", MediaID: "remote-0000"}}}}
	doc.Source.WatermarkExtraction = platform == contentimport.Xiaohongshu
	mid, err := importedMediaID(j, 0, doc.Source.Media[0])
	if err != nil {
		t.Fatal(err)
	}
	asset := tracking.Asset{ID: mid, Kind: "image", MIME: "image/png", Width: 100, Height: 100}
	payload, _ := json.Marshal(asset)
	reviewExec(t, db, "INSERT INTO tracking_records(tenant_id,kind,record_id,owner_id,payload,occurred_at) VALUES(?,'media',?,?,?,UTC_TIMESTAMP(6))", j.Tenant, mid, j.Owner, payload)
	draft, err := importDraft(j, doc, []tracking.Asset{asset})
	if err != nil {
		t.Fatal(err)
	}
	svc := tracking.New(tracking.NewSQLStore(db, 4, 4), tracking.Config{Tenant: j.Tenant, Enabled: true, ContentEnabled: true})
	source := map[string]string{"platform": string(j.Platform), "source_id": "12345", "source_account_id": "", "source_account_name": "", "source_author": ""}
	c, err := svc.SaveImportedDraft(ctx, scope, j.ID, draft, source)
	if err != nil {
		t.Fatal(err)
	}
	id := "_" + strings.Repeat("b", 31)
	version, rev := 0, 1
	state, code := "review", ""
	if status == "published" {
		version, rev = 1, 3
	}
	if status == "deleted" {
		state, code, rev = "failed", "invalid_draft", 2
		id = "-" + id[1:]
	}
	reviewExec(t, db, "UPDATE tracking_records SET record_id=?,payload=JSON_SET(payload,'$.content_id',?,'$.status',?,'$.title','作者后来修改的标题','$.revision',?,'$.version',?) WHERE kind='content' AND record_id=?", id, id, status, rev, version, c.ID)
	reviewExec(t, db, "UPDATE tracking_records SET content_id=?,record_id=? WHERE kind='import_provenance' AND record_id=?", id, id, c.ID)
	reviewExec(t, db, "UPDATE tracking_records SET content_id=?,payload=JSON_SET(payload,'$.content_id',?) WHERE kind='content_import_result' AND content_id=?", id, id, c.ID)
	docBytes, _ := json.Marshal(doc)
	reviewExec(t, db, "UPDATE content_import_jobs SET status=?,error_code=?,request_sent=TRUE,resolution_json=?,lease_token=IF(?='review','expired-lease',NULL),lease_until=IF(?='review',UTC_TIMESTAMP(6)-INTERVAL 1 HOUR,NULL)", state, code, docBytes, state, state)
	charge, refund, net := int64(9), int64(0), int64(9)
	hidden := false
	in := ImportReconciliation{Action: "close", Batch: "batch-01", Tenant: j.Tenant, ID: j.ID, Actor: 7, Owner: j.Owner, Key: j.Key, Platform: j.Platform, ContentID: id, ContentStatus: status, Revision: rev, Version: &version, Hidden: &hidden, Operator: 21, Reviewer: 22, EvidenceSHA256: strings.Repeat("a", 64), StatementSHA256: strings.Repeat("b", 64), FeeResult: "settled", Provider: "douyidou", SettlementRef: strings.Repeat("c", 64), ChargeMinor: &charge, RefundMinor: &refund, NetMinor: &net, Currency: "CNY"}
	if platform == contentimport.Channels {
		in.Provider = "yuanbao"
		in.FeeResult = "confirmed_free"
		charge, net = 0, 0
	}
	return db, jobs, in
}

func reviewState(t *testing.T, db *sql.DB, status string, expected int) string {
	t.Helper()
	var got, digest string
	var n int
	err := db.QueryRow("SELECT status,(SELECT COUNT(*) FROM content_import_reconciliations),SHA2(CONCAT_WS('|',idempotency_key,semantics_hash,request_sent,resolution_json,COALESCE(lease_token,''),COALESCE(lease_until,''),updated_at,error_code,COALESCE(history_hidden_at,''),(SELECT GROUP_CONCAT(SHA2(payload,256) ORDER BY kind,record_id) FROM tracking_records)),256) FROM content_import_jobs").Scan(&got, &n, &digest)
	if err != nil || status != got || n != expected || digest == "" {
		t.Fatalf("status=%s audit=%d err=%v", got, n, err)
	}
	return digest
}

func TestLegacyImportReconciliation(t *testing.T) {
	for _, status := range []string{"published", "draft", "deleted"} {
		t.Run(status, func(t *testing.T) {
			db, jobs, in := historicalImport(t, status)
			original, target := "review", "reconciled"
			if status == "deleted" {
				original, target = "failed", "removed"
			}
			ctx := t.Context()
			before := reviewState(t, db, original, 0)
			preview, err := ReconcileHistoricalImport(ctx, db, in, "")
			if err != nil || preview.Applied || len(preview.Digest) != 64 || preview.To != target {
				t.Fatal(preview, err)
			}
			if before != reviewState(t, db, original, 0) {
				t.Fatal("preview modified data")
			}
			if _, err = ReconcileHistoricalImport(ctx, db, in, strings.Repeat("1", 64)); err == nil {
				t.Fatal("stale approval")
			}
			var group sync.WaitGroup
			results := make(chan ImportReconciliationResult, 8)
			for i := 0; i < 8; i++ {
				group.Add(1)
				go func() {
					defer group.Done()
					result, err := ReconcileHistoricalImport(ctx, db, in, preview.Digest)
					if err != nil {
						t.Error(err)
						return
					}
					results <- result
				}()
			}
			group.Wait()
			close(results)
			count := 0
			for r := range results {
				if r.Applied {
					count++
				} else if !r.AlreadyApplied {
					t.Error("missing replay confirmation")
				}
			}
			if count != 1 || reviewState(t, db, target, 1) != before {
				t.Fatal("only one atomic close expected", count)
			}
			public, err := jobs.Get(ctx, in.Actor, in.ID)
			if err != nil || public.Status != target || public.ContentID != "" || public.CanRetry || public.Document != nil || public.LeaseToken != "" {
				t.Fatal("public job", err)
			}
			if _, err = jobs.Retry(ctx, in.Actor, in.ID); !errors.Is(err, contentimport.ErrConflict) {
				t.Fatal(err)
			}
			if err = jobs.Finish(ctx, in.ID, "expired-lease", "ready", "valid", ""); err == nil {
				t.Fatal("late worker")
			}
			undo := in
			undo.Action = "reverse"
			undo.Operator = 31
			undo.Reviewer = 32
			p, err := ReconcileHistoricalImport(ctx, db, undo, "")
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				r, err := ReconcileHistoricalImport(ctx, db, undo, p.Digest)
				if err != nil || r.Applied != (i == 0) {
					t.Fatal(r, err)
				}
			}
			if _, err := ReconcileHistoricalImport(ctx, db, in, preview.Digest); err == nil {
				t.Fatal("reopened a reversed batch")
			}
			if _, err := jobs.Claim(ctx, time.Now().Add(time.Hour), time.Minute); !errors.Is(err, contentimport.ErrNoJob) {
				t.Fatal("reversal reactivated worker", err)
			}
			if reviewState(t, db, original, 2) != before {
				t.Fatal("reversal changed original evidence")
			}
		})
	}
}

func TestLegacyImportEvidenceBoundaries(t *testing.T) {
	db, _, in := historicalImport(t, "published")
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	preview, err := ReconcileHistoricalImport(ctx, db, in, "")
	if err != nil {
		t.Fatal(err)
	}
	zero, over := int64(0), int64(10)
	cases := map[string]func(*ImportReconciliation){
		"wrong tenant":         func(r *ImportReconciliation) { r.Tenant = "Tenant-A" },
		"wrong actor":          func(r *ImportReconciliation) { r.Actor++ },
		"wrong owner":          func(r *ImportReconciliation) { r.Owner = "Designer-7" },
		"wrong task":           func(r *ImportReconciliation) { r.ID = strings.ToUpper(r.ID) },
		"wrong idempotency":    func(r *ImportReconciliation) { r.Key = strings.ToUpper(r.Key) },
		"wrong platform":       func(r *ImportReconciliation) { r.Platform = contentimport.Xiaohongshu },
		"different content":    func(r *ImportReconciliation) { r.ContentID = strings.ToUpper(r.ContentID) },
		"regular ID":           func(r *ImportReconciliation) { r.ContentID = "A" + r.ContentID[1:] },
		"wrong state":          func(r *ImportReconciliation) { r.ContentStatus = "draft" },
		"stale revision":       func(r *ImportReconciliation) { r.Revision-- },
		"no version":           func(r *ImportReconciliation) { r.Version = nil },
		"no visibility":        func(r *ImportReconciliation) { r.Hidden = nil },
		"one reviewer":         func(r *ImportReconciliation) { r.Operator = r.Reviewer },
		"missing file":         func(r *ImportReconciliation) { r.EvidenceSHA256 = "" },
		"no statement":         func(r *ImportReconciliation) { r.StatementSHA256 = "" },
		"no reference":         func(r *ImportReconciliation) { r.SettlementRef = "" },
		"unknown charge":       func(r *ImportReconciliation) { r.FeeResult = "unknown" },
		"wrong provider":       func(r *ImportReconciliation) { r.Provider = "yuanbao" },
		"no currency":          func(r *ImportReconciliation) { r.Currency = "" },
		"missing debit":        func(r *ImportReconciliation) { r.ChargeMinor = nil },
		"missing refund":       func(r *ImportReconciliation) { r.RefundMinor = nil },
		"missing net":          func(r *ImportReconciliation) { r.NetMinor = nil },
		"excess refund":        func(r *ImportReconciliation) { r.RefundMinor = &over },
		"incorrect net":        func(r *ImportReconciliation) { r.NetMinor = &zero },
		"unconfirmed zero":     func(r *ImportReconciliation) { r.ChargeMinor = &zero; r.NetMinor = &zero },
		"paid as free":         func(r *ImportReconciliation) { r.FeeResult = "confirmed_free" },
		"reverse before close": func(r *ImportReconciliation) { r.Action = "reverse" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			bad := in
			mutate(&bad)
			for _, approval := range []string{"", preview.Digest} {
				if _, err := ReconcileHistoricalImport(ctx, db, bad, approval); err == nil {
					t.Fatalf("accepted %s", name)
				}
			}
		})
	}
	in.FeeResult = "confirmed_free"
	in.ChargeMinor = &zero
	in.NetMinor = &zero
	if _, err := ReconcileHistoricalImport(ctx, db, in, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := ReconcileHistoricalImport(ctx, db, in, preview.Digest); err == nil {
		t.Fatal("fee changes require new approval")
	}
	reviewState(t, db, "review", 0)
}

func TestLegacyImportChangesAfterApproval(t *testing.T) {
	cases := map[string]string{
		"missing reviewer":              "DELETE FROM management_access WHERE user_id=22",
		"suspended operator":            "UPDATE users SET status='disabled' WHERE id=21",
		"CRM only":                      "UPDATE management_access SET scope='crm_only' WHERE user_id=22",
		"operator disabled":             "UPDATE management_access SET enabled=FALSE WHERE user_id=21",
		"changed approval permissions":  "UPDATE management_access SET version=version+1 WHERE user_id=21",
		"invalid platform override":     "UPDATE content_import_jobs SET resolution_json=JSON_SET(CONVERT(resolution_json USING utf8mb4),'$.source.media[0].download_platform','channels')",
		"non-provider URL":              "UPDATE content_import_jobs SET resolution_json=JSON_SET(CONVERT(resolution_json USING utf8mb4),'$.source.media[0].url','https://example.org/first.png')",
		"unknown":                       "UPDATE content_import_jobs SET status='uncertain',error_code='submission_uncertain'",
		"not drained":                   "UPDATE content_import_jobs SET status='downloading'",
		"active token":                  "UPDATE content_import_jobs SET lease_until=UTC_TIMESTAMP(6)+INTERVAL 1 DAY",
		"lease rotated":                 "UPDATE content_import_jobs SET lease_token='other-token'",
		"deleted by author":             "UPDATE tracking_records SET payload=JSON_SET(payload,'$.status','deleted') WHERE kind='content'",
		"new revision":                  "UPDATE tracking_records SET payload=JSON_SET(payload,'$.revision',4) WHERE kind='content'",
		"new version":                   "UPDATE tracking_records SET payload=JSON_SET(payload,'$.version',2) WHERE kind='content'",
		"edited without version":        "UPDATE tracking_records SET payload=JSON_SET(payload,'$.title','new title') WHERE kind='content'",
		"media owner":                   "UPDATE tracking_records SET owner_id='designer-8' WHERE kind='media'",
		"deleted media":                 "DELETE FROM tracking_records WHERE kind='media'",
		"wrong creator":                 "UPDATE tracking_records SET payload=JSON_SET(payload,'$.creator_id',8) WHERE kind='content'",
		"altered signature":             "UPDATE tracking_records SET payload=JSON_SET(payload,'$.signature', REPEAT('f',64)) WHERE kind='content_import_result'",
		"missing receipt":               "DELETE FROM tracking_records WHERE kind='content_import_result'",
		"missing permission":            "UPDATE workbench_organization_members SET enabled=FALSE",
		"owner denied":                  "INSERT INTO tracking_access(user_id,tenant_id,owner_id,enabled,updated_by,updated_at) VALUES(7,'tenant-a','designer-7',FALSE,1,NOW())",
		"merged actor":                  "UPDATE users SET merge_status='merged_source'",
		"provenance":                    "UPDATE tracking_records SET payload=JSON_SET(payload,'$.source.source_id','x') WHERE kind='import_provenance'",
		"semantic hash":                 "UPDATE content_import_jobs SET semantics_hash=REPEAT('0',64)",
		"invalid snapshot":              "UPDATE content_import_jobs SET resolution_json='{}'",
		"different input":               "UPDATE content_import_jobs SET resolution_json=JSON_SET(CONVERT(resolution_json USING utf8mb4),'$.source.title','different')",
		"duplicate receipt":             "INSERT INTO tracking_records(tenant_id,kind,record_id,owner_id,content_id,payload,occurred_at) SELECT tenant_id,kind,'other-key',owner_id,content_id,payload,occurred_at FROM tracking_records WHERE kind='content_import_result'",
		"duplicate source":              "INSERT INTO tracking_records(tenant_id,kind,record_id,owner_id,content_id,payload,occurred_at) SELECT tenant_id,kind,'other-id',owner_id,'other-id',payload,occurred_at FROM tracking_records WHERE kind='import_provenance'",
		"changed hiding":                "UPDATE content_import_jobs SET history_hidden_at=UTC_TIMESTAMP(6)",
		"rollback after journal insert": "CREATE TRIGGER reject_status BEFORE UPDATE ON content_import_jobs FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fixture failure'",
	}
	for name, q := range cases {
		t.Run(name, func(t *testing.T) {
			db, _, in := historicalImport(t, "published")
			ctx := t.Context()
			p, err := ReconcileHistoricalImport(ctx, db, in, "")
			if err != nil {
				t.Fatal(err)
			}
			reviewExec(t, db, q)
			state := "review"
			if name == "unknown" {
				state = "uncertain"
			} else if name == "not drained" {
				state = "downloading"
			}
			before := reviewState(t, db, state, 0)
			if _, err = ReconcileHistoricalImport(ctx, db, in, p.Digest); err == nil {
				t.Error("stale decision applied")
			}
			if reviewState(t, db, state, 0) != before {
				t.Fatal("failure changed evidence")
			}
			switch name {
			case "changed approval permissions", "edited without version", "lease rotated", "rollback after journal insert":
			default:
				if _, err := ReconcileHistoricalImport(ctx, db, in, ""); err == nil {
					t.Fatal("new preview accepted invalid evidence")
				}
			}
		})
	}
}

func TestLegacyImportHiddenAndReversal(t *testing.T) {
	db, jobs, in := historicalImport(t, "draft")
	ctx := t.Context()
	if err := jobs.DeleteHistory(ctx, in.Actor, []string{in.Owner}, in.ID); err != nil {
		t.Fatal(err)
	}
	*in.Hidden = true
	p, err := ReconcileHistoricalImport(ctx, db, in, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReconcileHistoricalImport(ctx, db, in, p.Digest); err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.Get(ctx, in.Actor, in.ID); !errors.Is(err, contentimport.ErrNotFound) {
		t.Fatal(err)
	}
	if list, err := jobs.List(ctx, in.Actor, []string{in.Owner}, 5); err != nil || len(list) != 0 {
		t.Fatal(err)
	}
	if _, err := jobs.Submit(ctx, contentimport.Request{Tenant: in.Tenant, Actor: in.Actor, Owner: in.Owner, Key: in.Key, Platform: in.Platform, URL: "https://v.douyin.com/example", Rights: "own"}); !errors.Is(err, contentimport.ErrConflict) {
		t.Fatal("hidden task resurrected", err)
	}
	in.Action = "reverse"
	bad := in
	bad.Batch = "other"
	if _, err = ReconcileHistoricalImport(ctx, db, bad, ""); err == nil {
		t.Fatal("different batch")
	}
	p, err = ReconcileHistoricalImport(ctx, db, in, "")
	if err != nil {
		t.Fatal(err)
	}
	reviewExec(t, db, "UPDATE tracking_records SET payload=JSON_SET(payload,'$.title','changed') WHERE kind='content'")
	if _, err = ReconcileHistoricalImport(ctx, db, in, p.Digest); err == nil {
		t.Fatal("evidence changed after close")
	}
	reviewState(t, db, "reconciled", 1)
}

func TestLegacyImportSourcePolicies(t *testing.T) {
	for _, platform := range []contentimport.Platform{contentimport.Channels, contentimport.Xiaohongshu} {
		t.Run(string(platform), func(t *testing.T) {
			db, _, in := historicalPlatform(t, "draft", platform)
			p, err := ReconcileHistoricalImport(t.Context(), db, in, "")
			if err != nil {
				t.Fatal(err)
			}
			if platform == contentimport.Xiaohongshu {
				reviewExec(t, db, "UPDATE content_import_jobs SET resolution_json=JSON_REMOVE(CONVERT(resolution_json USING utf8mb4),'$.source.watermark_extraction')")
				if _, err := ReconcileHistoricalImport(t.Context(), db, in, ""); err == nil {
					t.Error("unverified gallery accepted")
				}
				reviewExec(t, db, "UPDATE content_import_jobs SET resolution_json=JSON_SET(CONVERT(resolution_json USING utf8mb4),'$.source.watermark_extraction',CAST('true' AS JSON))")
				p, err = ReconcileHistoricalImport(t.Context(), db, in, "")
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err = ReconcileHistoricalImport(t.Context(), db, in, p.Digest); err != nil {
				t.Fatal(err)
			}
			reviewState(t, db, "reconciled", 1)
		})
	}
}
