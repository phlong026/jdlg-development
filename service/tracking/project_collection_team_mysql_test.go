package tracking

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

// Opt-in MySQL coverage for the live colleague directory. It uses the real
// organization/member SQL instead of the resolver hooks, so the team list,
// directory, content and copy paths run against the same store as production.
func TestTeamProjectCollectionWithMySQL(t *testing.T) {
	dsn := os.Getenv("JDLG_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set JDLG_TEST_MYSQL_DSN to a disposable loopback MySQL database")
	}
	config, err := mysql.ParseDSN(dsn)
	if err != nil || config.Net != "tcp" || config.DBName == "" {
		t.Fatal("MySQL fixture requires a local TCP DSN and explicit schema")
	}
	host, _, err := net.SplitHostPort(config.Addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("MySQL fixture only supports a loopback address")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal("could not open MySQL fixture")
	}
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Errorf("close team fixture: %v", closeErr)
		}
	})
	svc, owner := fixture(t)
	owner.Tenant = fmt.Sprintf("team-collection-test-%d", time.Now().UnixNano())
	svc.Config.Tenant = owner.Tenant
	svc.Store = NewSQLStore(db, 1, 1)
	fixtureID := time.Now().UnixNano()
	cleanupExec := func(query string, args ...any) {
		t.Helper()
		t.Cleanup(func() {
			if _, cleanupErr := db.Exec(query, args...); cleanupErr != nil {
				t.Errorf("cleanup team fixture: %v", cleanupErr)
			}
		})
	}
	insertUser := func(role, name string) int64 {
		t.Helper()
		result, insertErr := db.Exec(`INSERT INTO users(username,user_type,status,merge_status) VALUES(?,?,?,?)`,
			fmt.Sprintf("team-%s-%d", role, fixtureID), "miniprogram", "active", "normal")
		if insertErr != nil {
			t.Fatal(insertErr)
		}
		id, insertErr := result.LastInsertId()
		if insertErr != nil {
			t.Fatal(insertErr)
		}
		cleanupExec(`DELETE FROM users WHERE id=?`, id)
		if _, insertErr = db.Exec(`INSERT INTO user_profiles(user_id,nickname) VALUES(?,?)`, id, name); insertErr != nil {
			t.Fatal(insertErr)
		}
		cleanupExec(`DELETE FROM user_profiles WHERE user_id=?`, id)
		return id
	}
	insertOrganization := func(name string, members ...int64) int64 {
		t.Helper()
		result, insertErr := db.Exec(`INSERT INTO workbench_organizations(name,enabled,starts_at_ms,expires_at_ms) VALUES(?,TRUE,?,?)`,
			name, svc.Now().Add(-time.Hour).UnixMilli(), svc.Now().Add(time.Hour).UnixMilli())
		if insertErr != nil {
			t.Fatal(insertErr)
		}
		id, insertErr := result.LastInsertId()
		if insertErr != nil {
			t.Fatal(insertErr)
		}
		cleanupExec(`DELETE FROM workbench_organizations WHERE id=?`, id)
		for _, member := range members {
			if _, insertErr = db.Exec(`INSERT INTO workbench_organization_members(organization_id,user_id,enabled) VALUES(?,?,TRUE)`, id, member); insertErr != nil {
				t.Fatal(insertErr)
			}
		}
		cleanupExec(`DELETE FROM workbench_organization_members WHERE organization_id=?`, id)
		return id
	}
	ownerID := insertUser("owner", "作者甲")
	peerID := insertUser("peer", "同事乙")
	outsiderID := insertUser("outsider", "外部丙")
	insertOrganization(fmt.Sprintf("team-org-%d", fixtureID), ownerID, peerID)
	insertOrganization(fmt.Sprintf("team-outsider-org-%d", fixtureID), outsiderID)
	for _, query := range []string{"DELETE FROM tracking_tenant_lock WHERE tenant_id=?", "DELETE FROM tracking_records WHERE tenant_id=?"} {
		cleanupExec(query, owner.Tenant)
	}
	owner.Actor = ownerID
	peer := owner
	peer.Actor, peer.Owners = peerID, []string{"owner-b"}
	outsider := owner
	outsider.Actor, outsider.Owners = outsiderID, []string{"owner-c"}

	ctx := context.Background()
	source := publishNativeReferenceContent(t, svc, owner, "团队作品", "team-mysql-source")
	root, err := svc.SaveProjectCollection(ctx, owner, "", ProjectCollectionDraft{Title: "母合集", Owner: owner.Owners[0], IdempotencyKey: "team-mysql-root"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := svc.SaveProjectCollection(ctx, owner, "", ProjectCollectionDraft{
		Title: "子目录", Owner: owner.Owners[0], IdempotencyKey: "team-mysql-child", ParentID: &root.ID,
		Items: []ProjectCollectionItemInput{{ContentID: source.ID, ContentVersion: source.Version}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SaveProjectCollection(ctx, owner, "", ProjectCollectionDraft{
		Title: "空目录", Owner: owner.Owners[0], IdempotencyKey: "team-mysql-empty", ParentID: &child.ID,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.TeamProjectCollection(ctx, peer, root.ID); err == nil {
		t.Fatal("unshared root was readable")
	}
	root, err = svc.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := svc.TeamProjectCollection(ctx, peer, root.ID)
	if err != nil || tree.ItemCount != 1 || len(tree.Folders) != 3 {
		t.Fatalf("team tree=%+v err=%v", tree, err)
	}
	page, err := svc.TeamProjectCollections(ctx, peer, "", 10, ownerID)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != root.ID || page.Items[0].ItemCount != 1 || page.Items[0].AuthorName != "作者甲" {
		t.Fatalf("team list=%+v err=%v", page, err)
	}
	content, err := svc.TeamProjectCollectionItemContent(ctx, peer, root.ID, child.ID, source.ID, source.Version)
	if err != nil || content.Body == "" {
		t.Fatalf("team content=%+v err=%v", content, err)
	}
	if _, err = svc.TeamProjectCollection(ctx, outsider, root.ID); err == nil {
		t.Fatal("other organization opened team tree")
	}
	copied, err := svc.CopyTeamProjectCollection(ctx, peer, root.ID, ProjectCollectionCopyInput{Owner: peer.Owners[0], IdempotencyKey: "team-mysql-copy"})
	if err != nil || len(copied.Items) != 0 || copied.ChildCount != 1 || copied.TotalCount != 1 {
		t.Fatalf("team copy=%+v err=%v", copied, err)
	}
	replayed, err := svc.CopyTeamProjectCollection(ctx, peer, root.ID, ProjectCollectionCopyInput{Owner: peer.Owners[0], IdempotencyKey: "team-mysql-copy"})
	if err != nil || replayed.ID != copied.ID {
		t.Fatalf("team copy replay=%+v err=%v", replayed, err)
	}
	mine := copiedCollectionsByTitle(t, svc, peer, 3)
	copiedChild := mine["子目录"]
	if copiedChild.ParentID != copied.ID || mine["空目录"].ParentID != copiedChild.ID ||
		len(copiedChild.Items) != 1 || copiedChild.Items[0].ContentID != source.ID || !copiedChild.Items[0].Available {
		t.Fatalf("persisted team copy=%+v", mine)
	}
	detail, err := svc.ProjectCollection(ctx, owner, root.ID)
	if err != nil || detail.ReadableCount == nil || *detail.ReadableCount != 1 ||
		detail.DirectReadableCount == nil || *detail.DirectReadableCount != 0 || detail.DirectCount != 0 || detail.TotalCount != 1 {
		t.Fatalf("management detail counts=%+v err=%v", detail, err)
	}
	owned, err := svc.ProjectCollections(ctx, owner, "", 20)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, listed := range owned.Items {
		if listed.ID != root.ID {
			continue
		}
		found = true
		if listed.ReadableCount == nil || *listed.ReadableCount != 1 || listed.DirectReadableCount == nil ||
			*listed.DirectReadableCount != 0 || listed.TotalCount != 1 {
			t.Fatalf("management list counts=%+v", listed)
		}
	}
	if !found {
		t.Fatal("shared root missing from management list")
	}
	if _, err = svc.SetProjectCollectionTeamSharing(ctx, owner, root.ID, root.Revision, false); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.TeamProjectCollection(ctx, peer, root.ID); err == nil {
		t.Fatal("disabled team root remained readable")
	}

	// The mixed stream must read a root whose JSON omits parent_id (an empty
	// parent is omitempty) through the SQL hierarchy and switch-history CTE.
	fixed, err := svc.SaveProjectCollection(ctx, owner, "", ProjectCollectionDraft{
		Title: "旧根固定卡", Owner: owner.Owners[0], IdempotencyKey: "team-mysql-fixed-root",
		Items: []ProjectCollectionItemInput{{ContentID: source.ID, ContentVersion: source.Version}},
	})
	if err != nil {
		t.Fatal(err)
	}
	preview, err := svc.PreviewProjectCollection(ctx, owner, fixed.ID, fixed.Revision)
	if err != nil {
		t.Fatal(err)
	}
	publishedFixed, err := svc.PublishProjectCollection(ctx, owner, fixed.ID, fixed.Revision, preview.PreviewToken, "team-mysql-fixed-publish")
	if err != nil {
		t.Fatal(err)
	}
	mixed, err := svc.TeamProjectCollectionsIncludingPublished(ctx, peer, "", 10, 0)
	if err != nil || len(mixed.Items) != 1 || mixed.Items[0].ID != fixed.ID ||
		mixed.Items[0].Version != publishedFixed.Version || mixed.Items[0].ItemCount != 1 ||
		mixed.Items[0].EntryKind != projectCollectionEntryPublishedSnapshot || mixed.Items[0].TeamShared {
		t.Fatalf("SQL mixed fixed card=%+v err=%v", mixed, err)
	}
}
