package tracking

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"service/internal/testmysql"
)

func TestImportedDraftLostCommitReplyReadsBackAuthorizedResultMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	source, err := os.ReadFile("../sql/share_tracking_up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range strings.Split(string(source), ";") {
		if strings.Contains(stmt, "CREATE TABLE") {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				t.Fatal(err)
			}
		}
	}
	svc, scope := fixture(t)
	svc.Store = NewSQLStore(testmysql.LoseReply(t, db, "JDLG_TEST_MYSQL_DSN", "COMMIT"), 1, 1)
	draft := Draft{Owner: "owner-a", Title: "已保存草稿", Body: "原始正文", Rights: "authorized"}
	provenance := map[string]string{"platform": "wechat_article"}
	result, err := svc.SaveImportedDraft(ctx, scope, "import-lost-001", draft, provenance)
	if err != nil || result.ID == "" || result.Status != "draft" || result.Version != 0 {
		t.Fatalf("committed draft not recovered: id=%q err=%v", result.ID, err)
	}
	svc.Store = NewSQLStore(db, 1, 1)
	again, err := svc.SaveImportedDraft(ctx, scope, "import-lost-001", draft, provenance)
	if err != nil || again.ID != result.ID {
		t.Fatal("duplicate after restart", err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM tracking_records WHERE kind='content'").Scan(&count); err != nil || count != 1 {
		t.Fatal("expected one draft", count, err)
	}
	blocked := scope
	blocked.Manage = false
	if _, err := svc.SaveImportedDraft(ctx, blocked, "import-lost-001", draft, provenance); err == nil {
		t.Fatal("lost-reply path bypassed authorization")
	}
	draft.Title = "另一个输入"
	if _, err := svc.SaveImportedDraft(ctx, scope, "import-lost-001", draft, provenance); err == nil {
		t.Fatal("semantic mismatch accepted")
	}
	draft.Title = "已保存草稿"
	if _, err := svc.DeleteContentDraft(ctx, scope, result.ID, result.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveImportedDraft(ctx, scope, "import-lost-001", draft, provenance); err == nil {
		t.Fatal("deleted draft became available")
	}
}

func TestImportedDraftLostCommitRejectsMismatchedIdentityMySQL(t *testing.T) {
	db := testmysql.Open(t, "JDLG_TEST_MYSQL_DSN")
	testmysql.Apply(t, db, "share_tracking_up.sql")
	svc, scope := fixture(t)
	svc.Store = NewSQLStore(testmysql.LoseReply(t, db, "JDLG_TEST_MYSQL_DSN", "COMMIT"), 1, 1)
	draft := Draft{Owner: "owner-a", Title: "已保存草稿", Body: "原始正文", Rights: "authorized"}
	provenance := map[string]string{"platform": "wechat_article"}
	const key = "import-receipt-id"
	original, err := svc.SaveImportedDraft(t.Context(), scope, key, draft, provenance)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(t.Context(), `UPDATE tracking_records SET payload=JSON_SET(CONVERT(payload USING utf8mb4),'$.content_id','other-draft') WHERE kind='content' AND record_id=?`, original.ID); err != nil {
		t.Fatal(err)
	}
	svc.Store = NewSQLStore(db, 1, 1)
	if result, err := svc.SaveImportedDraft(t.Context(), scope, key, draft, provenance); err == nil || result.ID != "" {
		t.Fatalf("a different content ID cannot confirm a receipt: id=%q err=%v", result.ID, err)
	}
}
